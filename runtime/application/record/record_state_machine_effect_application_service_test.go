package record

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	actionservice "github.com/domainry/domainry-runtime/runtime/domain/action/service"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

func TestRecordStateMachineApplySelfEffectsLowersPatchIntoCandidate(t *testing.T) {
	called := 0
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(transition map[string]any, record recordmodel.Record, principal principalmodel.Principal) bool {
			recordID, candidate := record.RecordID, record.Data
			called++
			if recordID != "order-1" || principal.UserID != "user-1" {
				t.Fatalf("unexpected context record=%q principal=%#v", recordID, principal)
			}
			patch, _ := transition["self_patch"].(map[string]any)
			for key, value := range patch {
				candidate[key] = value
			}
			return len(patch) > 0
		},
	})
	object := stateMachineSelfEffectObject()
	candidate := map[string]any{"status": "approved"}
	changed, err := service.ApplySelfEffects(t.Context(), object, recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", map[string]any{"status": "draft"}, candidate), principalmodel.Principal{Principal: identitysdk.Principal{UserID: "user-1"}})
	if err != nil || !changed || called != 1 || candidate["reviewed"] != true {
		t.Fatalf("changed=%t called=%d candidate=%#v err=%v", changed, called, candidate, err)
	}
}

func TestStateMachineRejectsImplicitProjectOperationsBeforeReduction(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(map[string]any, recordmodel.Record, principalmodel.Principal) bool {
			t.Error("an unsupported operation reached the patch reducer")
			return false
		},
	})
	for name, patch := range map[string]map[string]any{
		"summary": {"patch": map[string]any{"output": "$document.ai_summary"}},
		"answer":  {"self_patch": map[string]any{"output": "$document.ai_answer"}},
		"version": {"effects": []any{map[string]any{"type": "patch_self", "patch": map[string]any{"output": "$record.version_plus_one"}}}},
		"group":   {"effect": map[string]any{"kind": "set_fields", "field": "output", "value": "$record.version_group_id_or_id"}},
		"custom":  {"effect": map[string]any{"type": "update_self", "field": "output", "value": "$custom.evaluate"}},
	} {
		t.Run(name, func(t *testing.T) {
			object := stateMachineSelfEffectObject()
			patch["from"], patch["to"] = "draft", "approved"
			object.Validations[0].Config["transitions"] = []any{patch}
			next := map[string]any{"status": "approved"}
			changed, err := service.ApplySelfEffects(t.Context(), object, recordmodel.Record{RecordID: "id"}.PolicyChange("update", map[string]any{"status": "draft"}, next), principalmodel.Principal{})
			if err == nil || changed || len(next) != 1 {
				t.Fatalf("unsupported patch: changed=%t next=%v error=%v", changed, next, err)
			}
		})
	}
}

func TestStateMachineAcceptsDeclaredValuesAndContext(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(map[string]any, recordmodel.Record, principalmodel.Principal) bool {
			return true
		},
	})
	object := stateMachineSelfEffectObject()
	object.Fields = []definitionmodel.FieldSchema{
		{Key: "version_plus_one", Type: "text"}, {Key: "label", Type: "text"},
		{Key: "owner", Type: "text"}, {Key: "time", Type: "datetime"}, {Key: "source", Type: "text"},
	}
	object.Validations[0].Config["transitions"] = []any{map[string]any{
		"from": "draft", "to": "approved",
		"self_patch": map[string]any{"label": "$record.version_plus_one", "owner": "$principal.user_id", "time": "$now"},
		"effects": []any{
			map[string]any{"type": "patch_self", "patch": map[string]any{"source": "$record.id"}},
			map[string]any{"type": "set_fields", "field": "label", "value": "$12.50"},
		},
	}}
	changed, err := service.ApplySelfEffects(t.Context(), object, recordmodel.Record{RecordID: "id"}.PolicyChange("update", map[string]any{"status": "draft"}, map[string]any{"status": "approved"}), principalmodel.Principal{})
	if err != nil || !changed {
		t.Fatalf("declared self patch: changed=%t err=%v", changed, err)
	}
}

func TestRecordStateMachineApplySelfEffectsSkipsNonTransitionInputs(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(map[string]any, recordmodel.Record, principalmodel.Principal) bool {
			t.Fatal("self patch must not run")
			return false
		},
	})
	tests := []struct {
		name   string
		object definitionmodel.ObjectSchema
		before map[string]any
		next   map[string]any
	}{
		{name: "nil before", object: stateMachineSelfEffectObject(), next: map[string]any{"status": "approved"}},
		{name: "same state", object: stateMachineSelfEffectObject(), before: map[string]any{"status": "draft"}, next: map[string]any{"status": "draft"}},
		{name: "unknown transition", object: stateMachineSelfEffectObject(), before: map[string]any{"status": "approved"}, next: map[string]any{"status": "archived"}},
		{name: "non state validation", object: definitionmodel.ObjectSchema{Validations: []definitionmodel.ValidationSchema{{Type: "required"}}}, before: map[string]any{"status": "draft"}, next: map[string]any{"status": "approved"}},
		{name: "non blocking state validation", object: definitionmodel.ObjectSchema{Validations: []definitionmodel.ValidationSchema{{Type: "state_machine", Severity: "warning", FieldKey: "status"}}}, before: map[string]any{"status": "draft"}, next: map[string]any{"status": "approved"}},
		{name: "empty field", object: definitionmodel.ObjectSchema{Validations: []definitionmodel.ValidationSchema{{Type: "state_machine", FieldKey: " "}}}, before: map[string]any{"status": "draft"}, next: map[string]any{"status": "approved"}},
		{name: "empty from", object: stateMachineSelfEffectObject(), before: map[string]any{"status": ""}, next: map[string]any{"status": "approved"}},
		{name: "empty to", object: stateMachineSelfEffectObject(), before: map[string]any{"status": "draft"}, next: map[string]any{"status": ""}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			changed, err := service.ApplySelfEffects(t.Context(), test.object, recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", test.before, test.next), principalmodel.Principal{})
			if err != nil || changed {
				t.Fatalf("changed=%t err=%v", changed, err)
			}
		})
	}
}

func TestStateMachineEffectStringNil(t *testing.T) {
	if got := stateMachineEffectString(nil); got != "" {
		t.Fatalf("value=%q", got)
	}
}

func TestStateMachinePreflightsAllPatches(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(_ map[string]any, record recordmodel.Record, _ principalmodel.Principal) bool {
			record.Data["reviewed"] = true
			return true
		},
	})
	object := stateMachineSelfEffectObject()
	object.Fields = []definitionmodel.FieldSchema{{Key: "reviewed", Type: "boolean"}}
	object.Validations = append(object.Validations, definitionmodel.ValidationSchema{
		Type: "state_machine", FieldKey: "phase", Config: map[string]any{"transitions": []any{
			map[string]any{"from": "a", "to": "b", "patch": map[string]any{"reviewed": "$record.missing"}},
		}},
	})
	next := map[string]any{"status": "approved", "phase": "b"}
	changed, err := service.ApplySelfEffects(t.Context(), object, recordmodel.Record{RecordID: "id"}.PolicyChange("update", map[string]any{"status": "draft", "phase": "a"}, next), principalmodel.Principal{})
	if err == nil || changed || len(next) != 2 {
		t.Fatalf("partial self patch: changed=%t next=%v err=%v", changed, next, err)
	}
}

func TestRecordStateMachineApplySelfEffectsWithoutReducerIsNoop(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{})
	changed, err := service.ApplySelfEffects(t.Context(), stateMachineSelfEffectObject(), recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", map[string]any{"status": "draft"}, map[string]any{"status": "approved"}), principalmodel.Principal{})
	if err != nil || changed {
		t.Fatalf("changed=%t err=%v", changed, err)
	}
}

func TestRecordStateMachineApplySelfEffectsReducerDeclinesPatch(t *testing.T) {
	service := NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
		ApplySelfPatch: func(map[string]any, recordmodel.Record, principalmodel.Principal) bool {
			return false
		},
	})
	changed, err := service.ApplySelfEffects(t.Context(), stateMachineSelfEffectObject(), recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", map[string]any{"status": "draft"}, map[string]any{"status": "approved"}), principalmodel.Principal{})
	if err != nil || changed {
		t.Fatalf("changed=%t err=%v", changed, err)
	}
}

func stateMachineSelfEffectObject() definitionmodel.ObjectSchema {
	return definitionmodel.ObjectSchema{Fields: []definitionmodel.FieldSchema{
		{Key: "status", Type: "text"}, {Key: "reviewed", Type: "boolean"}, {Key: "output", Type: "text"},
	}, Validations: []definitionmodel.ValidationSchema{{
		Type: "state_machine", FieldKey: "status", Config: map[string]any{
			"transitions": []any{map[string]any{"from": "draft", "to": "approved", "self_patch": map[string]any{"reviewed": true}}},
		},
	}}}
}

func TestRecordUpdateSelfPatchThroughMutationPlan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		patch map[string]any
		code  string
	}{
		{"metadata", map[string]any{"left": "$record.right", "right": "$record.left", "created": "$record.created_at", "previous": "$record.updated_at"}, ""},
		{"unknown reference", map[string]any{"left": "$record.typo"}, "backend.transition.self_patch_invalid"},
		{"unknown target", map[string]any{"typo": "value"}, "backend.transition.self_patch_invalid"},
		{"ambiguous target", map[string]any{"left": "a", " left": "b"}, "backend.transition.self_patch_invalid"},
		{"generated code", map[string]any{"reference": "override"}, recordvalidation.GeneratedCodeReadOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := recordmodel.Record{RecordID: "r1", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-02-01T00:00:00Z",
				Data: map[string]any{"left": "L", "right": "R", "status": "draft", "reference": "R1"}}
			repo := &updateEdgeRepository{found: true, record: original}
			deps := recordUpdateEdgeDependencies(repo)
			object := stateMachineSelfEffectObject()
			object.Key = "customer"
			object.Fields = append(object.Fields, definitionmodel.FieldSchema{Key: "reference", Type: "text", GeneratedCode: definitionmodel.GeneratedCode{Prefix: "R", TimeZone: "UTC"}})
			for _, key := range []string{"left", "right", "created", "previous"} {
				object.Fields = append(object.Fields, definitionmodel.FieldSchema{Key: key, Type: "text"})
			}
			object.Validations[0].Config["transitions"] = []any{map[string]any{
				"from": "draft", "to": "approved", "patch": tc.patch,
				"effect": map[string]any{"type": "set_fields", "field": "output", "value": "$record.left"},
			}}
			deps.ObjectForAction = func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
				return object, nil
			}
			deps.ValidatePolicies = func(_ context.Context, obj definitionmodel.ObjectSchema, change recordmodel.PolicyChange, p principalmodel.Principal) error {
				return recordvalidation.RecordValidateStateMachinePolicies(obj, change.Before, change.Candidate.Data, p)
			}
			deps.ApplySelfEffects = NewRecordStateMachineEffectApplicationService(RecordStateMachineEffectDependencies{
				ApplySelfPatch: actionservice.ActionApplyTransitionSelfPatch,
			}).ApplySelfEffects
			_, err := NewRecordUpdateApplicationService(deps).Update(t.Context(), object.Key, "r1", map[string]any{"status": "approved"}, recordUpdateFinalPrincipal())
			if tc.code != "" {
				if apperror.CodeOf(err) != tc.code || repo.commit.Record.RecordID != "" {
					t.Fatalf("expected %s before commit, got %v, commit=%v", tc.code, err, repo.commit.Record)
				}
				return
			}
			got := repo.commit.Record.Data
			if err != nil || got["left"] != "R" || got["right"] != "L" || got["output"] != "R" || got["created"] != original.CreatedAt || got["previous"] != original.UpdatedAt {
				t.Fatalf("committed data=%v err=%v", got, err)
			}
		})
	}
}
