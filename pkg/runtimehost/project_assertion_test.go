package runtimehost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestCheckProjectValidatesAssertionsAgainstEffectiveFields(t *testing.T) {
	const source = `{"schema_version":"1","project":{"key":"billing","name":"Billing","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"invoice":{"name":"Invoice","fields":{
 "gross":"currency!","net":"currency!","accepted":"boolean","remark":"text","label":"text","ratio":"percent!","day":"date","instant":"datetime","units":"integer!","size":"number!"},
 "field_policies":{"gross":{"numeric":{"precision":18,"scale":2,"currency_code":"CNY"}},"net":{"numeric":{"precision":18,"scale":3,"currency_code":"CNY"}}}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`
	options := minimalHostOptions()
	options.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(input string, rule runtimeext.CompareFields, assertion runtimeext.RequireTrue) ProjectCheckResult {
		t.Helper()
		if err := os.WriteFile(options.ModelFile, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		set := runtimeext.RecordPolicySet{ObjectKey: "invoice"}
		if rule.Key != "" {
			set.CompareFields = []runtimeext.CompareFields{rule}
		}
		if assertion.Key != "" {
			set.RequireTrue = []runtimeext.RequireTrue{assertion}
		}
		options.ProjectExtensions = func(ConnectorGateway) (runtimeext.ProjectExtensions, error) {
			return runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{set}}}, nil
		}
		return CheckProject(options)
	}
	amount := runtimeext.CompareFields{Key: "amount", Left: "net", Operator: runtimeext.CompareLTE, Right: "gross"}
	truth := runtimeext.RequireTrue{Key: "consent", Field: "accepted"}
	for _, r := range []runtimeext.CompareFields{
		amount, {}, {Key: "distinct", Left: "remark", Operator: runtimeext.CompareNE, Right: "label", Missing: runtimeext.CompareSkipMissing},
		{Key: "qty", Left: "units", Operator: runtimeext.CompareGT, Right: "size"},
	} {
		if res := check(source, r, truth); res.State != projectCheckStateValid {
			t.Fatalf("rule=%+v: %v", r, res.Diagnostics)
		}
	}
	if res := check(source, amount, runtimeext.RequireTrue{}); res.State != projectCheckStateValid {
		t.Fatalf("standalone rule: %v", res.Diagnostics)
	}
	for _, tc := range []struct {
		name      string
		edit      func(*runtimeext.CompareFields, *runtimeext.RequireTrue)
		old, next string
	}{
		{"different_unit", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) { r.Left = "ratio" }, "", ""},
		{"different_currency", nil, `"CNY"`, `"USD"`},
		{"unknown_currency", nil, `"CNY"`, `"XXX"`},
		{"unknown_field", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) { r.Right = "absent" }, "", ""},
		{"same_field", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) { r.Right = "net" }, "", ""},
		{"operator", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) { r.Operator = "matches" }, "", ""},
		{"optional_operand", nil, `"net":"currency!"`, `"net":"currency"`},
		{"missing_mode", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) { r.Missing = "unknown" }, "", ""},
		{"text_order", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) {
			r.Left, r.Right, r.Missing = "remark", "label", runtimeext.CompareRequireBoth
		}, "", ""},
		{"mixed_times", func(r *runtimeext.CompareFields, _ *runtimeext.RequireTrue) {
			r.Left, r.Right, r.Missing = "day", "instant", runtimeext.CompareSkipMissing
		}, "", ""},
		{"no_implicit_acceptance", nil, `"boolean"`, `"boolean=true"`},
		{"non_boolean", nil, `"boolean"`, `"integer"`},
		{"duplicate_rule_key", func(r *runtimeext.CompareFields, a *runtimeext.RequireTrue) { a.Key = r.Key }, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, a := amount, truth
			input := source
			if tc.edit != nil {
				tc.edit(&r, &a)
			} else {
				input = strings.Replace(source, tc.old, tc.next, 1)
			}
			result := check(input, r, a)
			if result.State != projectCheckStateInvalid || len(result.Diagnostics) == 0 || !strings.HasPrefix(result.Diagnostics[0].Path, "/definitions/record_policies/invoice/") {
				t.Fatalf("unexpected result: %+v", result.Diagnostics)
			}
		})
	}
}

func TestCheckModelOpenNumericEndpoints(t *testing.T) {
	opts := minimalHostOptions()
	opts.ModelFile = filepath.Join(t.TempDir(), "model.json")
	check := func(field string) ProjectCheckResult {
		t.Helper()
		source := `{"schema_version":"1","project":{"key":"items","name":"Items","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"line":{"name":"Line","fields":{"qty":"` + field + `"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`
		if err := os.WriteFile(opts.ModelFile, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckModel(opts)
	}
	open := check("integer=1;exclusive_min=0;exclusive_max=2")
	closed := check("integer=1;min=0;max=2")
	if open.State != projectCheckStateValid || closed.State != projectCheckStateValid || open.ModelContentHash == closed.ModelContentHash {
		t.Fatalf("identity: %v %v", open, closed)
	}
	for _, field := range []string{"integer;min=0;max=0", "number;exclusive_max=0", "currency=0.01;exclusive_min=0;max=0.01", "integer=0;exclusive_min=-0.1;exclusive_max=0.1"} {
		if res := check(field); res.State != projectCheckStateValid {
			t.Errorf("%s: %v", field, res.Diagnostics)
		}
	}
	for _, field := range []string{
		"integer=0;exclusive_min=0", "number=1;exclusive_max=1", "integer;exclusive_min=0;min=0", "currency;max=2;exclusive_max=2",
		"number;exclusive_min=1;max=1", "integer;exclusive_min=0;exclusive_max=1", "integer;exclusive_min=9223372036854775807",
		"currency;exclusive_min=0;exclusive_max=0.01", "currency=0.005;exclusive_min=0", "integer;min=5;exclusive_max=4",
		"text;exclusive_min=1", "integer;exclusive_max=", "number;exclusive_max=1e-100000",
	} {
		if res := check(field); res.State != projectCheckStateInvalid {
			t.Errorf("accepted %s", field)
		}
	}
}

func TestCheckProjectValidatesThresholdPermissionAndRelationGroup(t *testing.T) {
	type threshold = runtimeext.ThresholdPermission
	type group = runtimeext.AtLeastOneOf
	check := func(edit func(*threshold, *group), required bool) ProjectCheckResult {
		t.Helper()
		options := policyCheckOptions(t, func(set *runtimeext.RecordPolicySet, _ *runtimeext.HandlerDescriptor) {
			r := threshold{Key: "large", Field: "amount", Operator: runtimeext.CompareGT, Threshold: "5000.00", Permission: "purchase.approve"}
			g := group{Key: "context", Fields: []string{"client", "seller"}}
			if edit != nil {
				edit(&r, &g)
			}
			set.ThresholdPermissions = []threshold{r}
			set.AtLeastOneOf = []group{g}
		})
		b, err := os.ReadFile(options.ModelFile)
		if err != nil {
			t.Fatal(err)
		}
		model := strings.Replace(string(b), `"supplier":"text"`, `"supplier":"text","client":"relation->other","seller":"relation->other"`, 1)
		if required {
			model = strings.Replace(model, "relation->other", "relation!->other", 1)
		}
		if err := os.WriteFile(options.ModelFile, []byte(model), 0600); err != nil {
			t.Fatal(err)
		}
		return CheckProject(options)
	}
	if result := check(nil, false); result.State != projectCheckStateValid {
		t.Fatal(result.Diagnostics)
	}
	for name, edit := range map[string]func(*threshold, *group){
		"unknown permission":     func(r *threshold, _ *group) { r.Permission = "purchase.grant" },
		"cross object":           func(r *threshold, _ *group) { r.Permission = "other.update" },
		"wildcard":               func(r *threshold, _ *group) { r.Permission = "purchase.*" },
		"threshold field":        func(r *threshold, _ *group) { r.Field = "note" },
		"unknown field":          func(r *threshold, _ *group) { r.Field = "missing" },
		"operator":               func(r *threshold, _ *group) { r.Operator = runtimeext.CompareLT },
		"threshold rounding":     func(r *threshold, _ *group) { r.Threshold = "5000.001" },
		"invalid number":         func(r *threshold, _ *group) { r.Threshold = "NaN" },
		"unregistered operation": func(r *threshold, _ *group) { r.Operations = []string{"submit"} },
		"repeated operation":     func(r *threshold, _ *group) { r.Operations = []string{"create", "create"} },
		"one field":              func(_ *threshold, g *group) { g.Fields = g.Fields[:1] },
		"duplicated relation":    func(_ *threshold, g *group) { g.Fields[0] = "seller" },
		"missing relation":       func(_ *threshold, g *group) { g.Fields[0] = "unknown" },
		"not relation":           func(_ *threshold, g *group) { g.Fields[0] = "supplier" },
		"required relation":      nil,
		"shared key":             func(r *threshold, g *group) { g.Key = r.Key },
	} {
		t.Run(name, func(t *testing.T) {
			res := check(edit, edit == nil)
			if res.State != projectCheckStateInvalid || len(res.Diagnostics) == 0 || !strings.HasPrefix(res.Diagnostics[0].Path, "/definitions/record_policies/purchase/") {
				t.Fatalf("invalid policy not diagnosed by composition: %+v", res.Diagnostics)
			}
		})
	}
}
