package record

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

func TestProjectFieldLockAfterAutomation(t *testing.T) {
	catalog := recordvalidation.NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{
		{ObjectKey: "customer", FieldLocks: []definitionmodel.FieldLock{{Key: "fixed", StateField: "status", States: []string{"approved"}, Fields: []string{"amount"}}}},
	})
	for _, tc := range []struct {
		amount, code string
		writes       int
	}{
		{"20.000", "", 1}, {"20.01", "backend.policy.immutable_after_status", 0},
	} {
		t.Run(tc.amount, func(t *testing.T) {
			repo := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "r1", Data: map[string]any{"status": "approved", "amount": "20.00"}}}
			deps := recordUpdateEdgeDependencies(repo)
			deps.ObjectForAction = func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
				return definitionmodel.ObjectSchema{Key: "customer", Fields: []definitionmodel.FieldSchema{
					{Key: "name", Type: "text"}, {Key: "status", Type: "select", Validation: definitionmodel.FieldValidation{Options: []string{"approved"}}}, {Key: "amount", Type: "currency"},
				}}, nil
			}
			effects, commits, messages := 0, 0, 0
			repo.onCommit = func() { commits++ }
			deps.ValidatePolicies = func(_ context.Context, obj definitionmodel.ObjectSchema, change recordmodel.PolicyChange, actor principalmodel.Principal) error {
				prev, next, op := change.Before, change.Candidate.Data, change.Operation
				return catalog.Validate(obj, prev, next, op, "", actor)
			}
			deps.ApplySelfEffects = func(_ context.Context, _ definitionmodel.ObjectSchema, change recordmodel.PolicyChange, _ principalmodel.Principal) (bool, error) {
				effects++
				change.Candidate.Data["amount"] = tc.amount
				return true, nil
			}
			deps.AfterOutbox = func(context.Context, string, string, map[string]any, recordmodel.Record, principalmodel.Principal) ([]publicationmodel.Message, error) {
				messages++
				return nil, nil
			}
			_, err := NewRecordUpdateApplicationService(deps).Update(t.Context(), "customer", "r1", map[string]any{"name": "changed"}, recordUpdateFinalPrincipal())
			if (err == nil) != (tc.code == "") || (err != nil && apperror.CodeOf(err) != tc.code) || effects != 1 || commits != tc.writes || messages != tc.writes {
				t.Fatalf("err=%v effects=%d commits=%d outbox=%d", err, effects, commits, messages)
			}
		})
	}
}

func TestProjectAssertionsRecheckSelfEffectsBeforeOutbox(t *testing.T) {
	catalog := recordvalidation.NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{{
		ObjectKey:     "customer",
		RequireTrue:   []definitionmodel.RequireTrue{{Key: "terms", Field: "accepted"}},
		CompareFields: []definitionmodel.CompareFields{{Key: "within_limit", Left: "quantity", Operator: definitionmodel.CompareLTE, Right: "capacity"}},
	}})
	for _, tc := range []struct {
		name, key string
		value     any
		code      string
	}{
		{"comparison", "capacity", 0, "backend.policy.compare_fields"},
		{"truthy", "accepted", "yes", "backend.validation.boolean"},
		{"false", "accepted", false, "backend.policy.require_true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "r1", Data: map[string]any{"quantity": 1, "capacity": 2, "accepted": true}}}
			deps := recordUpdateEdgeDependencies(repo)
			deps.ObjectForAction = func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
				return definitionmodel.ObjectSchema{Key: "customer", Fields: []definitionmodel.FieldSchema{
					{Key: "quantity", Type: "integer", Required: true}, {Key: "capacity", Type: "integer", Required: true}, {Key: "accepted", Type: "boolean"}, {Key: "name", Type: "text"},
				}}, nil
			}
			effects := 0
			repo.onCommit = func() { t.Fatal("committed invalid self effect") }
			deps.PrepareInput = catalog.PrepareInput
			deps.ValidatePolicies = func(_ context.Context, obj definitionmodel.ObjectSchema, change recordmodel.PolicyChange, actor principalmodel.Principal) error {
				prev, next, op := change.Before, change.Candidate.Data, change.Operation
				return catalog.Validate(obj, prev, next, op, "", actor)
			}
			deps.ApplySelfEffects = func(_ context.Context, _ definitionmodel.ObjectSchema, change recordmodel.PolicyChange, _ principalmodel.Principal) (bool, error) {
				effects++
				change.Candidate.Data[tc.key] = tc.value
				return true, nil
			}
			deps.AfterOutbox = func(context.Context, string, string, map[string]any, recordmodel.Record, principalmodel.Principal) ([]publicationmodel.Message, error) {
				t.Fatal("generated outbox for invalid self effect")
				return nil, nil
			}
			_, err := NewRecordUpdateApplicationService(deps).Update(t.Context(), "customer", "r1", map[string]any{"name": "changed"}, recordUpdateFinalPrincipal())
			if effects != 1 || apperror.CodeOf(err) != tc.code {
				t.Fatalf("effects=%d, got %s %v", effects, apperror.CodeOf(err), err)
			}
		})
	}
}
