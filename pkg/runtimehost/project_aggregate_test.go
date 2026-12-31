package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

const aggregateHostProject = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
"objects":{
 "payment":{"name":"Payment","fields":{"limit":"currency!","capacity":"integer!","units":"integer!;unit=piece"},
 "field_policies":{"limit":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}},
 "refund":{"name":"Refund","fields":{"payment":"relation!->payment","amount":"currency!","qty":"integer!;unit=piece","status":"select![pending|posted|void]"},
 "field_policies":{"amount":{"numeric":{"precision":18,"scale":3,"currency_code":"CNY"}}},
 "constraints":{"total":{"related_aggregate":{"relation_field":"payment","aggregate":"sum","value_field":"amount","limit_field":"limit","status_field":"status","included_statuses":["posted","pending"]}}}}
},"roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestCheckModelRelatedAggregateReferencesAndUnits(t *testing.T) {
	o := minimalHostOptions()
	o.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(s string) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(o.ModelFile, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(o)
	}
	const source = aggregateHostProject
	const statuses = `["posted","pending"]`
	const sum = `"aggregate":"sum","value_field":"amount","limit_field":"limit"`
	units := strings.Replace(source, sum, `"aggregate":"sum","value_field":"qty","limit_field":"units"`, 1)
	count := strings.Replace(source, sum, `"aggregate":"count","limit_field":"capacity"`, 1)
	plain := strings.Replace(source, `,"status_field":"status","included_statuses":`+statuses, "", 1)
	a, b := check(source), check(strings.Replace(source, statuses, `["pending","posted"]`, 1))
	if a.State != projectCheckStateValid || b.State != projectCheckStateValid || a.ModelContentHash != b.ModelContentHash {
		t.Fatalf("aggregate identity: %+v %+v", a, b)
	}
	for _, s := range []string{count, units, plain, strings.Replace(source, statuses, `["pending"]`, 1)} {
		if res := check(s); res.State != projectCheckStateValid || res.ModelContentHash == a.ModelContentHash {
			t.Fatalf("valid model or hash: %+v", res)
		}
	}
	for _, tc := range []struct{ name, src, old, next string }{
		{"optional", source, "relation!", "relation"},
		{"non_relation", source, `"relation_field":"payment"`, `"relation_field":"qty"`},
		{"self", source, "->payment", "->refund"},
		{"optional_limit", source, `"limit":"currency!"`, `"limit":"currency"`},
		{"optional_amount", source, `"amount":"currency!"`, `"amount":"currency"`},
		{"missing_limit", source, `"limit_field":"limit"`, `"limit_field":"absent"`},
		{"different_type", source, `"value_field":"amount"`, `"value_field":"qty"`},
		{"wrong_currency", source, "CNY", "USD"},
		{"unknown_currency", source, "CNY", "XXX"},
		{"wrong_unit", units, "unit=piece", "unit=kg"},
		{"no_unit", units, ";unit=piece", ""},
		{"invalid_unit", units, "unit=piece", "unit=KG"},
		{"unsupported_aggregate", source, `"sum"`, `"average"`},
		{"custom_operator", source, `"sum"`, `"sum","operator":"gte"`},
		{"count_money", count, `"limit_field":"capacity"`, `"limit_field":"limit"`},
		{"count_value", source, `"sum"`, `"count"`},
		{"missing_statuses", source, statuses, "[]"},
		{"bad_status", source, statuses, `["cancelled"]`},
		{"duplicate_status", source, statuses, `["posted","posted"]`},
		{"optional_status", source, "select!", "select"},
		{"mixed", source, `"related_aggregate":`, `"conditional_unique":{},"related_aggregate":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := strings.Replace(tc.src, tc.old, tc.next, 1)
			if s == tc.src {
				t.Fatal("invalid fixture")
			}
			res := check(s)
			if res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 {
				t.Fatalf("accepted invalid declaration %+v", res)
			}
		})
	}
}

func TestCheckProjectRejectsSetUpdatesOnBothAggregateEndpoints(t *testing.T) {
	checkRejectedRelationSetUpdates(t, aggregateHostProject)
}

func checkRejectedRelationSetUpdates(t *testing.T, source string) {
	t.Helper()
	for _, target := range []string{"payment", "refund"} {
		opts := minimalHostOptions()
		opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
		if err := os.WriteFile(opts.ModelFile, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		opts.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
			d := runtimeext.HandlerDescriptor{ActionKey: "payment.adjust", ObjectKey: "payment", Kind: runtimeext.HandlerKindRecordOperation, InputType: "example.com/billing.Input", OutputType: "example.com/billing.Output", HandlerRevision: "1", ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: target, Operations: []string{runtimeext.ObjectCapabilityConditionalUpdateMany}}}}
			return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{projectCheckBusinessHandler{descriptor: d}}}, nil
		}
		res := CheckProject(opts)
		if res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 || res.Diagnostics[0].Code != "project_definition.set_mutation_unsupported" {
			t.Fatalf("bulk %s: %+v", target, res.Diagnostics)
		}
	}
}
