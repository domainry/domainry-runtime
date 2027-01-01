package integrationtest

import (
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func (p purchaseFixture) perform(actor principalmodel.Principal, action, id, key string, in map[string]any) actionmodel.ActionInvocationResult {
	p.t.Helper()
	r, err := p.invoke(actor, action, id, key, in)
	if err != nil || r.Status != "success" {
		p.t.Fatalf("%s as %s: %s %v %v", action, actor.RoleKey, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	return r
}

func (p purchaseFixture) publish(version, limit int) {
	p.t.Helper()
	actor := p.actor("rule_admin", "publisher")
	p.perform(actor, "publish_rule", "", fmt.Sprintf("publish-%d", version), map[string]any{"expected_version": version, "limit_cents": limit})
}

func (p purchaseFixture) openAmount(key string, amount int) string {
	p.t.Helper()
	input := purchaseInput()
	input["lines"] = []any{lineItem("A", 1, amount-1), lineItem("B", 1, 1)}
	return p.purchaseID(p.apply("open_draft", "", "new-"+key, input))
}

func (p purchaseFixture) terms(id, status string, revision, version, limit, total int) recordmodel.Record {
	p.t.Helper()
	row, err := p.app.Records.GetRecord(p.t.Context(), "purchase", id, p.buyer)
	if err != nil {
		p.t.Fatal(err)
	}
	for k, want := range map[string]any{"status": status, "revision": revision, "rule_version": version, "limit_cents": limit, "total_cents": total, "applicant": p.buyer.UserID} {
		if fmt.Sprint(row.Data[k]) != fmt.Sprint(want) {
			p.t.Fatalf("%s: expected %s=%v in %v", id, k, want, row.Data)
		}
	}
	return row
}

func purchaseRevision(n int) map[string]any { return map[string]any{"revision": n} }

func TestPurchaseApprovalBoundaries(t *testing.T) {
	p := purchases(t, nil)
	low := p.openAmount("low", 500000)
	high := p.openAmount("high", 500001)
	if _, err := p.invoke(p.buyer, "submit", low, "missing", purchaseRevision(1)); apperror.CodeOf(err) != "purchase.rule_missing" {
		t.Fatalf("unconfigured rule: %v", err)
	}
	p.publish(0, 500000)
	p.apply("submit", low, "submit-low", purchaseRevision(1))
	p.apply("submit", high, "submit-high", purchaseRevision(1))
	lower := p.terms(low, "pending_review", 2, 1, 500000, 500000)
	higher := p.terms(high, "pending_manager", 2, 1, 500000, 500001)
	observed := map[string]any{
		"limit_cents": lower.Data["limit_cents"], "at_limit": lower.Data["total_cents"], "at_status": lower.Data["status"],
		"above_limit": higher.Data["total_cents"], "above_status": higher.Data["status"],
	}
	p.viewerPurchase(high).observe(observed)
	purchaseObservation(t, "T2-P1", observed)
	manager, reviewer := p.actor("manager", "manager"), p.actor("reviewer", "reviewer")
	for _, tc := range []struct {
		actor            principalmodel.Principal
		action, id, code string
	}{
		{p.buyer, "approve", high, "backend.action.permission_denied"},
		{p.actor("manager", p.buyer.UserID), "approve", high, "purchase.self_approval"},
		{p.actor("reviewer", p.buyer.UserID), "review", low, "purchase.self_approval"},
		{manager, "approve", low, "purchase.wrong_approver"},
		{reviewer, "review", high, "purchase.wrong_approver"},
		{p.buyer, "discard_draft", high, "purchase.not_draft"},
	} {
		_, err := p.invoke(tc.actor, tc.action, tc.id, "denied-"+tc.actor.RoleKey+"-"+tc.id+"-"+tc.action, purchaseRevision(2))
		if apperror.CodeOf(err) != tc.code {
			t.Errorf("expected %s for %s as %s, got %s %v", tc.code, tc.action, tc.actor.RoleKey, apperror.CodeOf(err), err)
		}
	}
	if len(p.rows("purchase_decision")) != 2 {
		t.Fatal("denied operation wrote a decision")
	}
	p.perform(reviewer, "review", low, "reviewed", purchaseRevision(2))
	p.perform(manager, "approve", high, "approved", purchaseRevision(2))
	p.perform(manager, "approve", high, "approved", purchaseRevision(2))
	p.terms(low, "approved", 3, 1, 500000, 500000)
	p.terms(high, "approved", 3, 1, 500000, 500001)
	logs := p.rows("purchase_decision")
	if len(logs) != 4 {
		t.Fatalf("decision count=%d", len(logs))
	}
	for _, log := range logs {
		actor := p.buyer.UserID
		if log.Data["after_status"] == "approved" {
			actor = reviewer.UserID
			if log.Data["purchase"] == high {
				actor = manager.UserID
			}
		}
		if log.Data["actor"] != actor || log.Data["applicant"] != p.buyer.UserID || fmt.Sprint(log.Data["rule_version"]) != "1" || log.Data["decided_at"] == nil {
			t.Fatalf("decision: %v", log.Data)
		}
	}
}

func TestPurchaseApprovalRuleChange(t *testing.T) {
	p := purchases(t, nil)
	manager, reviewer := p.actor("manager", "manager"), p.actor("reviewer", "reviewer")
	p.publish(0, 500000)
	done := p.openAmount("done", 600000)
	pending := p.openAmount("pending", 600000)
	p.apply("submit", done, "submit-done", purchaseRevision(1))
	p.apply("submit", pending, "submit-pending", purchaseRevision(1))
	p.perform(manager, "approve", done, "approved", purchaseRevision(2))
	before := p.terms(done, "approved", 3, 1, 500000, 600000)
	prior := p.rows("purchase_decision")
	p.publish(1, 800000)
	if _, err := p.invoke(p.actor("rule_admin", "publisher"), "publish_rule", "", "old", map[string]any{"expected_version": 1, "limit_cents": 700000}); apperror.CodeOf(err) != "purchase.rule_conflict" {
		t.Fatalf("stale policy change: %v", err)
	}
	if _, err := p.invoke(p.buyer, "publish_rule", "", "bad", map[string]any{"expected_version": 2, "limit_cents": 900000}); err == nil {
		t.Fatal("buyer changed rule")
	}
	if _, err := p.invoke(reviewer, "review", pending, "premature", purchaseRevision(2)); apperror.CodeOf(err) != "purchase.wrong_approver" {
		t.Fatal(err)
	}
	p.terms(pending, "pending_manager", 2, 1, 500000, 600000)
	p.perform(manager, "approve", pending, "old-terms", purchaseRevision(2))
	p.terms(pending, "approved", 3, 1, 500000, 600000)
	fresh := p.openAmount("new", 600000)
	p.apply("submit", fresh, "submit-new", purchaseRevision(1))
	p.terms(fresh, "pending_review", 2, 2, 800000, 600000)
	p.perform(reviewer, "review", fresh, "new-terms", purchaseRevision(2))
	p.terms(fresh, "approved", 3, 2, 800000, 600000)
	after := p.terms(done, "approved", 3, 1, 500000, 600000)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("completed purchase changed")
	}
	logs := p.rows("purchase_decision")
	if len(prior) != 3 || len(logs) != 6 {
		t.Fatalf("logs before=%d after=%d", len(prior), len(logs))
	}
	for _, old := range prior {
		found := false
		for _, row := range logs {
			if row.RecordID == old.RecordID && reflect.DeepEqual(old, row) {
				found = true
			}
		}
		if !found {
			t.Fatalf("lost historical decision: %s", old.RecordID)
		}
	}
	rules := p.rows("purchase_rule")
	if len(rules) != 2 {
		t.Fatalf("rules: %v", rules)
	}
	for _, r := range rules {
		if r.Data["published_by"] != "publisher" || r.Data["effective_at"] == nil {
			t.Fatalf("unaudited rule: %v", r.Data)
		}
	}
}

func TestPurchaseApprovalConcurrentPublication(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	publisher := p.actor("rule_admin", "publisher")
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, limit := range []int{800000, 900000} {
		wg.Go(func() {
			<-start
			_, err := p.invoke(publisher, "publish_rule", "", fmt.Sprintf("rule-%d", limit), map[string]any{"expected_version": 1, "limit_cents": limit})
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if code := apperror.CodeOf(err); code != "purchase.rule_conflict" && code != "backend.mutation.unique_conflict" {
			// Either the winner was already visible at the read, or both writers
			// observed version one and the unique version constraint broke the tie.
			t.Fatalf("unexpected publish failure: %s %v", apperror.CodeOf(err), err)
		}
	}
	if wins != 1 || len(p.rows("purchase_rule")) != 2 {
		t.Fatalf("won %d publications", wins)
	}
}

func TestPurchaseApprovalRuleTenantScope(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	other := p
	other.buyer = p.actorFor("other", "buyer", p.buyer.UserID)
	order := other.openAmount("tenant", 600000)
	if _, err := other.invoke(other.buyer, "submit", order, "before-policy", purchaseRevision(1)); apperror.CodeOf(err) != "purchase.rule_missing" {
		t.Fatalf("foreign policy: %s %v", apperror.CodeOf(err), err)
	}
	other.publish(0, 800000)
	other.apply("submit", order, "submitted", purchaseRevision(1))
	other.terms(order, "pending_review", 2, 1, 800000, 600000)
	id := p.openAmount("tenant", 600000)
	p.apply("submit", id, "submitted", purchaseRevision(1))
	p.terms(id, "pending_manager", 2, 1, 500000, 600000)
	if _, err := p.invoke(p.actor("reviewer", "reviewer"), "review", order, "cross-tenant", purchaseRevision(2)); err == nil {
		t.Fatal("tenant changed another tenant's purchase")
	}
	other.terms(order, "pending_review", 2, 1, 800000, 600000)
}

func TestPurchaseApprovalConcurrentDecision(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	id := p.openAmount("race", 500001)
	p.apply("submit", id, "submit", purchaseRevision(1))
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, source := range []actionmodel.ActionSource{actionmodel.ActionSourceAgent, actionmodel.ActionSourceHTTP} {
		actor := p.actor("manager", string(source))
		wg.Go(func() {
			<-start
			_, err := p.app.Actions.Invoke(t.Context(), source, actionmodel.ActionInvocation{
				ObjectKey: "purchase", ActionKey: "purchase.approve", RecordID: id, Input: purchaseRevision(2), Principal: actor, IdempotencyKey: "approval-" + string(source)})
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for err := range results {
		if err == nil {
			wins++
		} else if apperror.CodeOf(err) != "purchase.revision_conflict" {
			t.Fatalf("unexpected approval conflict: %v", err)
		}
	}
	if wins != 1 || len(p.rows("purchase_decision")) != 2 {
		t.Fatalf("won %d approvals", wins)
	}
	p.terms(id, "approved", 3, 1, 500000, 500001)
}

type viewerPurchaseRead struct {
	listed, detail recordmodel.Record
	lineCount      int
	orders, lines  int
}

// A returned key with a null value is still exposed. Never copy the restricted
// values into the QA archive, even if the policy fails.
func (v viewerPurchaseRead) observe(state map[string]any) {
	for prefix, row := range map[string]recordmodel.Record{"viewer_list_": v.listed, "viewer_detail_": v.detail} {
		state[prefix+"total_cents"] = row.Data["total_cents"]
		for _, field := range []string{"limit_cents", "rule_version"} {
			_, present := row.Data[field]
			state[prefix+"has_"+field] = present
		}
	}
	state["viewer_line_count"] = v.lineCount
}

func TestPurchaseViewerObservationDetectsNullAndRedactsValues(t *testing.T) {
	var v viewerPurchaseRead
	v.listed.Data = map[string]any{"limit_cents": nil, "total_cents": 500001}
	v.detail.Data = map[string]any{"rule_version": 12345, "total_cents": 500001}
	state := map[string]any{}
	v.observe(state)
	if len(state) != 7 || state["viewer_list_has_limit_cents"] != true || state["viewer_detail_has_limit_cents"] != false ||
		state["viewer_list_has_rule_version"] != false || state["viewer_detail_has_rule_version"] != true ||
		state["viewer_list_total_cents"] != 500001 || state["viewer_detail_total_cents"] != 500001 || state["viewer_line_count"] != 0 {
		t.Fatal("viewer evidence must bind presence to each surface and omit restricted values")
	}
}

func (p purchaseFixture) viewerPurchase(id string) viewerPurchaseRead {
	t := p.t
	t.Helper()
	service := p.app.Records
	page, err := service.ListRecords(t.Context(), "purchase", recordmodel.RecordListQuery{}, p.viewer)
	if err != nil {
		t.Fatal(err)
	}
	read := viewerPurchaseRead{orders: len(page.Items)}
	for _, row := range page.Items {
		if row.RecordID == id {
			if read.listed.RecordID != "" {
				t.Fatal("duplicate viewer list entry")
			}
			read.listed = row
		}
	}
	read.detail, err = service.GetRecord(t.Context(), "purchase", id, p.viewer)
	if err != nil || read.detail.RecordID != id || read.listed.RecordID != id {
		t.Fatalf("viewer list and detail must include the submitted purchase: %v", err)
	}
	lines, err := service.ListRecords(t.Context(), "purchase_line", recordmodel.RecordListQuery{}, p.viewer)
	if err != nil {
		t.Fatal(err)
	}
	read.lines = len(lines.Items)
	for _, line := range lines.Items {
		if line.Data["purchase"] == id {
			read.lineCount++
		}
	}
	return read
}

func TestPurchaseViewerSeesLinesWithoutApprovalTerms(t *testing.T) {
	p := purchases(t, nil)
	p.publish(0, 500000)
	id := p.openAmount("visible", 500001)
	p.apply("submit", id, "submit", purchaseRevision(1))
	// A submitted purchase has both values. Checking a draft would pass
	// even if the field policy were missing.
	p.terms(id, "pending_manager", 2, 1, 500000, 500001)
	read := p.viewerPurchase(id)
	for _, row := range []recordmodel.Record{read.listed, read.detail} {
		if row.RecordID != id || row.Data["status"] != "pending_manager" || fmt.Sprint(row.Data["total_cents"]) != "500001" {
			t.Fatalf("viewer lost purchase details: %v", row.Data)
		}
		for _, field := range []string{"limit_cents", "rule_version"} {
			if _, present := row.Data[field]; present {
				t.Errorf("viewer received %s", field)
			}
		}
	}
	if read.orders != 1 || read.lines != 2 || read.lineCount != 2 {
		t.Fatalf("viewer orders=%d, lines=%d, linked=%d", read.orders, read.lines, read.lineCount)
	}
	for _, obj := range []string{"purchase_rule", "purchase_decision"} {
		if _, err := p.app.Records.ListRecords(t.Context(), obj, recordmodel.RecordListQuery{}, p.viewer); apperror.KindOf(err) != apperror.KindForbidden {
			t.Errorf("viewer should not be able to read %s: %v", obj, err)
		}
	}
}
