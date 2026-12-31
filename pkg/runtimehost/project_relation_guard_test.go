package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const guardHostProject = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
"objects":{
 "payment":{"name":"Payment","fields":{"phase":"select![active|trial|blocked]","qty":"integer!;unit=piece"}},
 "refund":{"name":"Refund","fields":{"payment":"relation!->payment","units":"integer!;unit=piece","status":"select![pending|posted|void]"},
 "constraints":{
 "state":{"related_state":{"relation_field":"payment","target_field":"phase","allowed_values":["trial","active"],"status_field":"status","included_statuses":["posted","pending"]}},
 "single":{"related_limit":{"relation_field":"payment","value_field":"units","limit_field":"qty"}}}}
},"roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestCheckModelRelatedGuards(t *testing.T) {
	o := minimalHostOptions()
	o.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(source string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(o.ModelFile, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(o)
	}
	const src = guardHostProject
	const values = `["trial","active"]`
	a, b, c := check(src), check(strings.Replace(src, values, `["active","trial"]`, 1)), check(strings.Replace(src, values, `["trial"]`, 1))
	if a.State != projectCheckStateValid || b.State != projectCheckStateValid || c.State != projectCheckStateValid || a.ModelContentHash == "" || a.ModelContentHash != b.ModelContentHash || a.ModelContentHash == c.ModelContentHash {
		t.Fatalf("identity %v %v %v", a, b, c)
	}
	for _, tc := range []struct{ name, old, replacement string }{
		{"optional", "relation!", "relation"},
		{"self", "->payment", "->refund"},
		{"chained", `"relation_field":"payment"`, `"relation_field":"payment.account"`},
		{"query", `"target_field"`, `"query":{},"target_field"`},
		{"bypass", `"target_field"`, `"system_lookup":true,"target_field"`},
		{"non_state", `"target_field":"phase"`, `"target_field":"qty"`},
		{"unknown_state", values, `["unknown"]`},
		{"empty_set", values, `[]`},
		{"duplicate_state", values, `["trial","trial"]`},
		{"unknown_child_status", `["posted","pending"]`, `["new"]`},
		{"unpaired_filter", `"status_field":"status",`, ""},
		{"mixed", `"related_state":`, `"related_limit":{},"related_state":`},
		{"unit", "unit=piece", "unit=kg"},
		{"missing_unit", ";unit=piece", ""},
		{"operator", `"limit_field"`, `"operator":"gt","limit_field"`},
		{"sum", `"limit_field"`, `"aggregate":"sum","limit_field"`},
		{"missing_limit", `"limit_field":"qty"`, `"limit_field":"missing"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := strings.Replace(src, tc.old, tc.replacement, 1)
			if model == src {
				t.Fatal("unchanged fixture")
			}
			if result := check(model); result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0 {
				t.Fatalf("accepted invalid model %+v", result)
			}
		})
	}
	money := strings.NewReplacer("related_aggregate", "related_limit", `"aggregate":"sum",`, "").Replace(aggregateHostProject)
	if check(money).State != projectCheckStateValid || check(strings.Replace(money, "CNY", "USD", 1)).State != projectCheckStateInvalid {
		t.Fatal("currency identity")
	}
}

func TestCheckProjectRejectsSetUpdatesOnGuardEndpoints(t *testing.T) {
	checkRejectedRelationSetUpdates(t, guardHostProject)
}
