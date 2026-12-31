package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestCheckModelValidatesRestoreTargetAndMarkers(t *testing.T) {
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	const src = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
"objects":{"purchase":{"name":"Purchase","lifecycle_policy":{"mode":"soft_delete_only","restore_status":"draft"},
"fields":{"status":"select![draft|pending|deleted]=draft","deleted_at":"datetime","deleted_by":"text"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`
	check := func(old, next string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(opts.ModelFile, []byte(strings.Replace(src, old, next, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	draft, pending := check("", ""), check(`"draft"`, `"pending"`)
	if draft.State != projectCheckStateValid || pending.State != projectCheckStateValid || draft.ModelContentHash == pending.ModelContentHash {
		t.Fatalf("restore identity: %+v %+v", draft, pending)
	}
	for _, e := range [][2]string{
		{`"draft"`, `"missing"`}, {`"draft"`, `"deleted"`}, {`,"restore_status":"draft"`, ""},
		{"soft_delete_only", "mutable"}, {"restore_status", "active_status"}, {"|deleted", ""}, {"select!", "select"}, {"=draft", "=deleted"},
		{"deleted_by", "deletion"}, {"datetime", "date"}, {"text", "text!"}, {"text", "text=admin"},
	} {
		if res := check(e[0], e[1]); res.State != projectCheckStateInvalid {
			t.Errorf("accepted %v", e)
		}
	}
}

func TestCheckProjectMatchesRestoreTransitionAndAuthority(t *testing.T) {
	check := func(to, op string) ProjectCheckResult {
		t.Helper()
		opts := policyCheckOptions(t, func(set *runtimeext.RecordPolicySet, d *runtimeext.HandlerDescriptor) {
			d.ObjectCapabilities[0].Operations = []string{op}
			set.StateMachine.Transitions = []runtimeext.Transition{{From: "deleted", To: to, ActionKey: d.ActionKey}}
		})
		data, err := os.ReadFile(opts.ModelFile)
		if err != nil {
			t.Fatal(err)
		}
		source := strings.Replace(string(data), `"status":"select![draft|approved]=draft"`, `"status":"select![draft|approved|deleted]=draft","deleted_at":"datetime","deleted_by":"text"`, 1)
		source = strings.Replace(source, `"name":"Purchase"`, `"name":"Purchase","lifecycle_policy":{"mode":"soft_delete_only","restore_status":"draft"}`, 1)
		if err := os.WriteFile(opts.ModelFile, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckProject(opts)
	}
	if res := check("draft", runtimeext.ObjectCapabilityRestore); res.State != projectCheckStateValid {
		t.Fatal(res.Diagnostics)
	}
	for _, tc := range [][2]string{{"draft", runtimeext.ObjectCapabilityUpdate}, {"approved", runtimeext.ObjectCapabilityRestore}} {
		if res := check(tc[0], tc[1]); res.State != projectCheckStateInvalid {
			t.Errorf("accepted: %v", tc)
		}
	}
}
