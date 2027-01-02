package policy

import (
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestActionNextSelectOption(t *testing.T) {
	object := definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{
		{Key: "status", Config: map[string]any{"options": []any{"draft", "open", "lost"}}},
		{Key: "empty", Config: map[string]any{}},
	}}
	if next, ok := ActionNextSelectOption(object, "status", "draft"); !ok || next != "open" {
		t.Fatalf("next=%q ok=%v", next, ok)
	}
	if next, ok := ActionNextSelectOption(object, "status", "open"); !ok || next != "lost" {
		t.Fatalf("lost transition next=%q ok=%v", next, ok)
	}
	if next, ok := ActionNextSelectOption(object, "status", "lost"); ok || next != "" {
		t.Fatalf("last option next=%q ok=%v", next, ok)
	}
	if next, ok := ActionNextSelectOption(object, "status", ""); !ok || next != "draft" {
		t.Fatalf("first=%q ok=%v", next, ok)
	}
	for _, test := range []struct{ field, current string }{{"status", "unknown"}, {"empty", ""}, {"missing", ""}} {
		if _, ok := ActionNextSelectOption(object, test.field, test.current); ok {
			t.Fatalf("unexpected next for %#v", test)
		}
	}
}

func TestActionMakerCheckerPolicies(t *testing.T) {
	principal := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "checker"}}
	action := definitionmodel.ActionSchema{AssurancePolicy: &definitionmodel.ActionAssurancePolicy{
		RequiredMethods: []string{definitionmodel.ActionAssuranceMakerChecker}, MakerField: "entered_by",
	}}
	for _, test := range []struct {
		name    string
		maker   any
		allowed bool
	}{
		{"self", " checker ", false},
		{"other", "sender", true},
		{"missing", nil, false},
		{"blank", " ", false},
		{"not a user id", []string{"sender"}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := recordmodel.Record{Data: map[string]any{
				"entered_by": test.maker, "created_by": "someone", "submitted_by": "someone", "owner": "checker",
			}}
			err := ActionValidateMakerChecker(action, row, principal)
			if test.allowed && err != nil || !test.allowed && apperror.CodeOf(err) != "backend.action.maker_checker_denied" {
				t.Fatalf("maker check = %v", err)
			}
		})
	}
	row := recordmodel.Record{Data: map[string]any{"entered_by": "sender", "created_by": "sender"}}
	for _, actor := range []principalmodel.Principal{
		{Principal: identitysdk.Principal{Known: true}}, {Principal: identitysdk.Principal{UserID: "checker"}},
	} {
		if err := ActionValidateMakerChecker(action, row, actor); err == nil {
			t.Error("accepted unidentified actor")
		}
	}
	action.AssurancePolicy.MakerField = ""
	if err := ActionValidateMakerChecker(action, row, principal); err == nil {
		t.Error("inferred the maker from another field")
	}
	if err := ActionValidateMakerChecker(definitionmodel.ActionSchema{}, row, principal); err != nil {
		t.Fatalf("disabled policy: %v", err)
	}
}

func TestActionScalarHelpers(t *testing.T) {
	for _, test := range []struct {
		value any
		want  bool
		ok    bool
	}{{true, true, true}, {false, false, true}, {"true", true, true}, {"1", true, true}, {" YES ", true, true}, {"false", false, true}, {"0", false, true}, {"no", false, true}, {"unknown", false, false}, {1, false, false}} {
		got, ok := ActionBoolValue(test.value)
		if got != test.want || ok != test.ok {
			t.Fatalf("bool %#v=%v,%v", test.value, got, ok)
		}
	}
	if !actionIsEmptyValue(nil) || !actionIsEmptyValue(" ") || actionIsEmptyValue(0) {
		t.Fatal("empty-value classification mismatch")
	}
}

func TestActionCollectionHelpers(t *testing.T) {
	values := ActionUniqueNonEmptyStrings([]string{" one ", "", "one", "two"})
	if len(values) != 2 || values[0] != "one" || values[1] != "two" {
		t.Fatalf("values=%#v", values)
	}
	original := map[string]any{"one": 1}
	clone := ActionCloneData(original)
	clone["one"] = 2
	if original["one"] != 1 || clone["one"] != 2 {
		t.Fatalf("original=%#v clone=%#v", original, clone)
	}
}
