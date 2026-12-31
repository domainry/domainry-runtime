package validation

import (
	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	"testing"
)

func TestProjectComparisonOperatorDirectionsAndIntegerPrecision(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "line", Fields: []definitionmodel.FieldSchema{
		{Key: "left", Type: "integer", Required: true}, {Key: "right", Type: "integer", Required: true},
	}}
	const value int64 = 9007199254740993
	for _, tc := range []struct {
		operator             definitionmodel.ComparisonOperator
		less, equal, greater bool
	}{
		{definitionmodel.CompareLT, true, false, false},
		{definitionmodel.CompareLTE, true, true, false},
		{definitionmodel.CompareGT, false, false, true},
		{definitionmodel.CompareGTE, false, true, true},
		{definitionmodel.CompareEQ, false, true, false},
		{definitionmodel.CompareNE, true, false, true},
	} {
		t.Run(string(tc.operator), func(t *testing.T) {
			set := definitionmodel.RecordPolicySet{ObjectKey: object.Key, CompareFields: []definitionmodel.CompareFields{
				{Key: "check", Left: "left", Right: "right", Operator: tc.operator},
			}}
			policies := NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{set})
			set.CompareFields[0].Left = "changed"
			for i, ok := range []bool{tc.less, tc.equal, tc.greater} {
				data := map[string]any{"left": value + int64(i) - 1, "right": value}
				err := policies.Validate(object, nil, data, "create", "", principalmodel.Principal{})
				if (err == nil) != ok || err != nil && apperror.CodeOf(err) != "backend.policy.compare_fields" {
					t.Errorf("%v: %v", data, err)
				}
				if err != nil && apperror.ParamsOf(err)["policy"] != "check" {
					t.Errorf("error lacks rule key: %v", apperror.ParamsOf(err))
				}
			}
		})
	}
}

func TestProjectComparisonMissingAndLiteralText(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "address", Fields: []definitionmodel.FieldSchema{{Key: "from", Type: "text"}, {Key: "to", Type: "long_text"}}}
	rule := definitionmodel.CompareFields{Key: "different", Left: "from", Operator: definitionmodel.CompareNE, Right: "to", Missing: definitionmodel.CompareRequireBoth}
	for _, data := range []map[string]any{nil, {"from": "A"}, {"to": "B"}, {"from": " ", "to": "B"}} {
		if err := validateFieldComparison(obj, rule, data); apperror.CodeOf(err) != "backend.policy.comparison_required" {
			t.Fatalf("require_both %+v: %v", data, err)
		}
		skip := rule
		skip.Missing = definitionmodel.CompareSkipMissing
		if err := validateFieldComparison(obj, skip, data); err != nil {
			t.Fatalf("skip_missing %+v: %v", data, err)
		}
	}
	if err := validateFieldComparison(obj, rule, map[string]any{"from": "A", "to": "A"}); apperror.CodeOf(err) != "backend.policy.compare_fields" {
		t.Fatalf("equal text: %v", err)
	}
	if err := validateFieldComparison(obj, rule, map[string]any{"from": "A", "to": "A "}); err != nil {
		t.Fatalf("text changed by comparison: %v", err)
	}
}

func TestProjectComparisonUsesEachDecimalContract(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "discount", Fields: []definitionmodel.FieldSchema{
		{Key: "offer", Type: "percent", Config: map[string]any{"scale": 2, "rounding_mode": "half_even"}},
		{Key: "cap", Type: "percent", Config: map[string]any{"scale": 3}},
	}}
	rule := definitionmodel.CompareFields{Key: "cap", Left: "offer", Operator: definitionmodel.CompareLT, Right: "cap", Missing: definitionmodel.CompareRequireBoth}
	if err := validateFieldComparison(obj, rule, map[string]any{"offer": "1.225", "cap": "1.221"}); err != nil {
		t.Fatalf("expected 1.22 < 1.221: %v", err)
	}
	if err := validateFieldComparison(obj, rule, map[string]any{"offer": 1.22, "cap": "1.221"}); err == nil {
		t.Fatal("float accepted for an exact field")
	}
}
