package integrationtest

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

// Each phase runs in a fresh executable with the same project file and
// SQLite database. The parent owns the files and never opens the database.
func TestPurchaseIterationRestart(t *testing.T) {
	const phaseKey = "DOMAINRY_TEST_PURCHASE_PHASE"
	if phase := os.Getenv(phaseKey); phase != "" {
		model, err := os.ReadFile("model.json")
		if err != nil {
			t.Fatal(err)
		}
		runPurchasePhase(t, phase, string(model))
		return
	}
	dir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(phase string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestPurchaseIterationRestart$", "-test.v")
		cmd.Dir = dir
		cmd.Env = append(cmd.Environ(), phaseKey+"="+phase)
		output, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(output, []byte("--- PASS: TestPurchaseIterationRestart")) {
			t.Fatalf("phase %s: %v\n%s", phase, err, output)
		}
		t.Logf("%s: %s", phase, output)
	}
	check := func(model string, valid bool) string {
		t.Helper()
		path := filepath.Join(dir, "model.json")
		if err := os.WriteFile(path, []byte(model), 0600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		rc := runtimehost.RunCommand([]string{"check"}, &stdout, &stderr, runtimehost.Options{
			Identity:  runtimehost.BuildIdentity{RuntimeVersion: "test", RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
			ModelFile: path, ProjectExtensions: procurement.Extensions,
		})
		var result runtimehost.ProjectCheckResult
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
			t.Fatalf("preflight: %v %s", err, stderr.String())
		}
		if valid {
			if rc != 0 || result.State != "valid" || result.ModelContentHash == "" {
				t.Fatalf("valid preflight: %+v", result)
			}
		} else {
			if rc != 1 || result.State != "invalid" || len(result.Diagnostics) != 1 || result.Diagnostics[0].Code != "project_model.initial_admin_role_invalid" || result.Diagnostics[0].Path != "/project/initial_tenant_administrator_role" {
				t.Fatalf("wrong diagnostic: %+v", result)
			}
			d := result.Diagnostics[0]
			if d.Owner != "project_model" || !strings.Contains(d.Remediation, "roles") || !strings.Contains(d.Remediation, "check") {
				t.Fatalf("missing repair guidance: %+v", d)
			}
			t.Logf("preflight blocked %s at %s, %s", d.Code, d.Path, d.Remediation)
		}
		return result.ModelContentHash
	}
	original := procurement.Model()
	version := check(original, true)
	run("seed")
	check(strings.Replace(original, `"initial_tenant_administrator_role": "buyer"`, `"initial_tenant_administrator_role": "undeclared"`, 1), false)
	if check(original, true) != version {
		t.Fatal("repair changed the project model")
	}
	run("upgrade")
	run("verify")
}

func runPurchasePhase(t *testing.T, phase, source string) {
	t.Helper()
	p := openPurchases(t, source, "procurement.db", nil)
	manager, reviewer := p.actor("manager", "manager"), p.actor("reviewer", "reviewer")
	if phase == "seed" {
		p.publish(0, 500000)
	}
	// Reuse exact Action keys across process restarts. Lost receipts would
	// create duplicate purchases and be caught by the snapshot and counts.
	done := p.openAmount("done", 600000)
	pending := p.openAmount("pending", 600000)
	var staleErr error
	switch phase {
	case "seed":
		p.apply("submit", done, "submit-done", purchaseRevision(1))
		p.apply("submit", pending, "submit-pending", purchaseRevision(1))
		p.perform(manager, "approve", done, "approve-done", purchaseRevision(2))
		p.terms(done, "approved", 3, 1, 500000, 600000)
		p.terms(pending, "pending_manager", 2, 1, 500000, 600000)
		purchaseSnapshot(t, p, "initial", true)
		return
	case "upgrade":
		purchaseSnapshot(t, p, "initial", false)
		p.publish(1, 800000)
		p.terms(pending, "pending_manager", 2, 1, 500000, 600000)
		if _, err := p.invoke(reviewer, "review", pending, "wrong-branch", purchaseRevision(2)); apperror.CodeOf(err) != "purchase.wrong_approver" {
			t.Fatalf("old terms lost: %v", err)
		}
		p.perform(manager, "approve", pending, "approve-pending", purchaseRevision(2))
		fresh := p.openAmount("fresh", 600000)
		p.apply("submit", fresh, "submit-fresh", purchaseRevision(1))
		p.terms(fresh, "pending_review", 2, 2, 800000, 600000)
		if _, err := p.invoke(p.actor("reviewer", p.buyer.UserID), "review", fresh, "self", purchaseRevision(2)); apperror.CodeOf(err) != "purchase.self_approval" {
			t.Fatalf("self review: %v", err)
		}
		p.perform(reviewer, "review", fresh, "review-fresh", purchaseRevision(2))
		purchaseSnapshot(t, p, "upgraded", true)
	case "verify":
		p.publish(1, 800000)
		p.perform(manager, "approve", done, "approve-done", purchaseRevision(2))
		_, staleErr = p.invoke(p.actor("rule_admin", "publisher"), "publish_rule", "", "stale-rule", map[string]any{"expected_version": 1, "limit_cents": 700000})
		if apperror.CodeOf(staleErr) != "purchase.rule_conflict" {
			t.Fatalf("stale rule changed: %v", staleErr)
		}
	default:
		t.Fatal("invalid phase")
	}
	_, buyerErr := p.invoke(p.buyer, "publish_rule", "", "buyer-"+phase, map[string]any{"expected_version": 2, "limit_cents": 900000})
	if apperror.CodeOf(buyerErr) != "backend.action.permission_denied" {
		t.Fatalf("buyer changed rule: %v", buyerErr)
	}
	if _, err := p.invoke(p.viewer, "open_draft", "", "viewer-"+phase, purchaseInput()); apperror.CodeOf(err) != "backend.action.permission_denied" {
		t.Fatalf("viewer wrote: %v", err)
	}
	completed := p.terms(done, "approved", 3, 1, 500000, 600000)
	inFlight := p.terms(pending, "approved", 3, 1, 500000, 600000)
	fresh := p.terms(p.openAmount("fresh", 600000), "approved", 3, 2, 800000, 600000)
	purchaseSnapshot(t, p, "upgraded", false)
	if phase == "verify" {
		decisions := p.rows("purchase_decision")
		approvedFrom := map[string]any{}
		for _, r := range decisions {
			if r.Data["after_status"] == "approved" {
				id, ok := r.Data["purchase"].(string)
				if !ok || id == "" || approvedFrom[id] != nil {
					t.Fatal("missing or repeated approval reference")
				}
				approvedFrom[id] = r.Data["before_status"]
			}
		}
		purchaseObservation(t, "T6-P1", map[string]any{
			"original_limit": completed.Data["limit_cents"], "completed_status": completed.Data["status"],
			"inflight_rule": inFlight.Data["rule_version"], "inflight_route": approvedFrom[inFlight.RecordID],
			"new_limit": fresh.Data["limit_cents"], "new_amount": fresh.Data["total_cents"], "new_rule": fresh.Data["rule_version"],
			"new_route": approvedFrom[fresh.RecordID], "decision_count": len(decisions),
		})
		purchaseObservation(t, "T6-N1", map[string]any{
			"stale_error": apperror.CodeOf(staleErr), "buyer_error": apperror.CodeOf(buyerErr),
			"rule_count": len(p.rows("purchase_rule")), "order_count": len(p.rows("purchase")), "line_count": len(p.rows("purchase_line")),
		})
	}
}

func purchaseSnapshot(t *testing.T, p purchaseFixture, name string, write bool) {
	t.Helper()
	want := map[string]int{"purchase": 3, "purchase_line": 6, "purchase_rule": 2, "purchase_decision": 6}
	if name == "initial" {
		want = map[string]int{"purchase": 2, "purchase_line": 4, "purchase_rule": 1, "purchase_decision": 3}
	}
	records := map[string]map[string]json.RawMessage{}
	for object, count := range want {
		rows := p.rows(object)
		if len(rows) != count {
			t.Fatalf("%s: got %d want %d", object, len(rows), count)
		}
		records[object] = map[string]json.RawMessage{}
		for _, r := range rows {
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			records[object][r.RecordID] = data
		}
	}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	path := name + ".json"
	if write {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return
	}
	previous, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(previous, data) {
		t.Fatalf("%s records changed across restart/replay: %v", name, err)
	}
	t.Logf("%s unchanged %v", name, want)
}
