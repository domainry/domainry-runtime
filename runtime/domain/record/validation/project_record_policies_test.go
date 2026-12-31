package validation

import (
	"maps"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestProjectPolicyCandidateAndImmutableSnapshot(t *testing.T) {
	flag := false
	set := definitionmodel.RecordPolicySet{ObjectKey: "order",
		RequireWhen: []definitionmodel.RequireWhen{
			{Key: "approved_amount", Field: "state", OneOf: []string{"approved"}, RequiredFields: []string{"amount"}},
			{Key: "manual", Field: "external", EqualsBool: &flag, RequiredFields: []string{"manual"}},
			{Key: "fallback", Field: "reference", Missing: true, RequiredFields: []string{"reason"}},
		},
		FieldLocks: []definitionmodel.FieldLock{{Key: "approved_terms", StateField: "state", States: []string{"approved"}, Fields: []string{"amount"}}},
	}
	catalog := NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{set})
	// Editing the registration material after compilation cannot change live rules.
	set.RequireWhen[0].OneOf[0] = "draft"
	set.RequireWhen[0].RequiredFields[0] = "unknown"
	flag = true
	set.FieldLocks[0].Fields[0] = "note"
	object := definitionmodel.ObjectSchema{Key: "order", Fields: []definitionmodel.FieldSchema{{Key: "amount", Type: "integer"}}}
	before := map[string]any{"state": "approved", "amount": int64(9007199254740993), "external": false, "manual": false, "reason": "explicit"}
	for _, tc := range []struct {
		field string
		value any
		want  string
	}{
		{"note", "new", ""},
		{"amount", int64(9007199254740992), "backend.policy.immutable_after_status"},
		{"reason", " ", "backend.policy.required_when"},
		{"manual", nil, "backend.policy.required_when"},
		{"manual", 0, ""},
	} {
		t.Run(tc.field, func(t *testing.T) {
			next := maps.Clone(before)
			next[tc.field] = tc.value
			err := catalog.Validate(object, before, next, "update", "", principalmodel.Principal{})
			if tc.want == "" && err != nil || tc.want != "" && apperror.CodeOf(err) != tc.want {
				t.Fatalf("%s: %v", tc.field, err)
			}
		})
	}
	for _, state := range []string{"draft", "approved"} {
		next := map[string]any{"state": state, "reference": "provided", "external": true}
		err := catalog.Validate(object, nil, next, "create", "", principalmodel.Principal{})
		if (state == "approved") != (err != nil) {
			t.Fatalf("enum condition on %s: %v", state, err)
		}
	}
}

func TestProjectStateRequiresTrustedAuthorizedActionAndFinalImage(t *testing.T) {
	set := definitionmodel.RecordPolicySet{ObjectKey: "order", StateMachine: &definitionmodel.StateMachine{
		Field: "state", Initial: "draft", Transitions: []definitionmodel.Transition{{From: "draft", To: "approved", ActionKey: "order.approve", RequiredFields: []string{"supplier"}, UnchangedFields: []string{"amount"}}},
	}}
	catalog := NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{set})
	input := map[string]any{}
	if err := catalog.PrepareInput("order", input, true); err != nil || input["state"] != "draft" {
		t.Fatalf("initial state: %v %v", input, err)
	}
	actor := principalmodel.Principal{SystemScope: principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "validate record rules"), SystemCapabilities: []string{"order.approve"}}
	object := definitionmodel.ObjectSchema{Key: "order", Fields: []definitionmodel.FieldSchema{{Key: "amount", Type: "integer"}}}
	before := map[string]any{"state": "draft", "supplier": "A", "amount": int64(10)}
	for _, tc := range []struct {
		name      string
		principal principalmodel.Principal
		key       string
		field     string
		value     any
		code      string
	}{
		{"missing origin", actor, "", "supplier", "A", "backend.transition.action_required"},
		{"different handler", actor, "order.edit", "supplier", "A", "backend.transition.action_required"},
		{"no approval authority", principalmodel.Principal{}, "order.approve", "supplier", "A", "backend.transition.action_required"},
		{"derived amount", actor, "order.approve", "amount", 11, "backend.transition.field_changed"},
		{"cleared required field", actor, "order.approve", "supplier", nil, "backend.transition.required_field"},
		{"cleared state", actor, "order.approve", "state", nil, "backend.transition.state_required"},
		{"valid", actor, "order.approve", "amount", 10, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := maps.Clone(before)
			next["state"] = "approved"
			next[tc.field] = tc.value
			err := catalog.Validate(object, before, next, "update", tc.key, tc.principal)
			if tc.code == "" && err != nil || tc.code != "" && apperror.CodeOf(err) != tc.code {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		})
	}
}
