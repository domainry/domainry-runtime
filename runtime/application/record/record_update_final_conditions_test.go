package record

import (
	"context"
	"errors"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type recordUpdateEmptyCodeError struct{}

func (recordUpdateEmptyCodeError) Error() string                  { return "empty code" }
func (recordUpdateEmptyCodeError) ErrorCode() string              { return " " }
func (recordUpdateEmptyCodeError) ErrorParams() map[string]string { return nil }

func recordUpdateFinalPrincipal() principalmodel.Principal {
	return recordFullAccessPrincipal(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "admin"}})
}

func TestRecordUpdateSchedulerAndOptimisticConditionEdges(t *testing.T) {
	principal := recordUpdateFinalPrincipal()
	repository := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "run-1", UpdatedAt: "revision", Data: map[string]any{"version": "invalid"}}}
	dependencies := recordUpdateEdgeDependencies(repository)
	dependencies.ObjectForAction = func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
		return definitionmodel.ObjectSchema{Key: "record_timer", Config: map[string]any{"record_timer_runtime": true}}, nil
	}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), "record_timer", "timer-1", map[string]any{}, principal); apperror.CodeOf(err) != "backend.record_timer.runtime_api_required" {
		t.Fatalf("scheduler guard error = %v", err)
	}

	dependencies = recordUpdateEdgeDependencies(repository)
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), "customer", "run-1", map[string]any{"expected_updated_at": " ", "expected_version": 1}, principal); apperror.CodeOf(err) != "backend.record.version_conflict" {
		t.Fatalf("invalid actual version error = %v", err)
	}
}

func TestRecordUpdateProjectStageAndOptionalShortCircuitEdges(t *testing.T) {
	principal := recordUpdateFinalPrincipal()
	object := definitionmodel.ObjectSchema{Key: "pipeline_item", Fields: []definitionmodel.FieldSchema{
		{Key: "name", Type: "text"}, {Key: "current_stage", Type: "text"}, {Key: "last_transition_at", Type: "datetime"}, {Key: "version", Type: "number"}, {Key: "status", Type: "text"},
	}}
	repository := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "item-1", UpdatedAt: "revision", Data: map[string]any{"current_stage": "old", "version": float64(7), "status": "open"}}}
	dependencies := recordUpdateEdgeDependencies(repository)
	dependencies.ObjectForAction = func(principalmodel.Principal, string, string) (definitionmodel.ObjectSchema, error) {
		return object, nil
	}
	dependencies.CanAccess = nil
	dependencies.CanWrite = nil
	dependencies.Now = func() time.Time { return time.Date(2026, 7, 20, 7, 8, 9, 0, time.UTC) }
	updated, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), object.Key, "item-1", map[string]any{"current_stage": "new"}, principal)
	if err != nil || updated.Data["version"] != float64(7) || updated.Data["last_transition_at"] != nil {
		t.Fatalf("undeclared stage behavior in update=%#v err=%v", updated, err)
	}
	repository.record = recordmodel.Record{RecordID: "item-2", UpdatedAt: "revision", Data: map[string]any{"name": "before", "current_stage": "old", "version": float64(2), "status": "open"}}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), object.Key, "item-2", map[string]any{"name": "after"}, principal); err != nil {
		t.Fatalf("pipeline non-stage patch error = %v", err)
	}
	repository.record = recordmodel.Record{RecordID: "item-3", UpdatedAt: "revision", Data: map[string]any{"current_stage": "old", "version": float64(2), "status": "open"}}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), object.Key, "item-3", map[string]any{"current_stage": "new"}, principal); err != nil {
		t.Fatalf("pipeline valid-version transition error = %v", err)
	}

	// A transition candidate with no before-hook must still proceed safely.
	regularRepository := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "customer-1", Data: map[string]any{"name": "before", "status": "open", "version": float64(1)}}}
	regular := recordUpdateEdgeDependencies(regularRepository)
	regular.RunBefore = nil
	regular.AfterOutbox = func(context.Context, string, string, map[string]any, recordmodel.Record, principalmodel.Principal) ([]publicationmodel.Message, error) {
		return nil, nil
	}
	regular.UpdatedTriggers = func(string, map[string]any, map[string]any) []string {
		return []string{"record_updated:customer.status"}
	}
	regular.PrepareWorkflow = nil
	if _, err := NewRecordUpdateApplicationService(regular).Update(t.Context(), "customer", "customer-1", map[string]any{"status": "closed"}, principal); err != nil {
		t.Fatalf("optional transition update error = %v", err)
	}
	regularRepository.record = recordmodel.Record{RecordID: "customer-2", Data: map[string]any{"name": "before", "status": "open", "version": float64(1)}}
	regular.UpdatedTriggers = nil
	if _, err := NewRecordUpdateApplicationService(regular).Update(t.Context(), "customer", "customer-2", map[string]any{"name": "after"}, principal); err != nil {
		t.Fatalf("non-transition outbox update error = %v", err)
	}
}

func TestRecordUpdateSecondPassFailuresAndValidationEdges(t *testing.T) {
	principal := recordUpdateFinalPrincipal()
	baseRecord := recordmodel.Record{RecordID: "customer-1", Data: map[string]any{"name": "before", "status": "open", "age": float64(20), "version": float64(1)}}
	edgeErr := errors.New("second pass failed")

	repository := &updateEdgeRepository{found: true, record: baseRecord}
	dependencies := recordUpdateEdgeDependencies(repository)
	policyCalls := 0
	dependencies.ValidatePolicies = func(context.Context, definitionmodel.ObjectSchema, recordmodel.PolicyChange, principalmodel.Principal) error {
		policyCalls++
		if policyCalls == 2 {
			return edgeErr
		}
		return nil
	}
	dependencies.ApplySelfEffects = func(context.Context, definitionmodel.ObjectSchema, recordmodel.PolicyChange, principalmodel.Principal) (bool, error) {
		return true, nil
	}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), "customer", "customer-1", map[string]any{"name": "after"}, principal); !errors.Is(err, edgeErr) {
		t.Fatalf("second policy error = %v", err)
	}

	repository = &updateEdgeRepository{found: true, record: baseRecord}
	dependencies = recordUpdateEdgeDependencies(repository)
	relationCalls := 0
	dependencies.PlanRelations = func(context.Context, definitionmodel.ObjectSchema, map[string]any, principalmodel.Principal) ([]recordmodel.RelatedTargetVersion, error) {
		relationCalls++
		if relationCalls == 2 {
			return nil, edgeErr
		}
		return nil, nil
	}
	dependencies.ApplySelfEffects = func(context.Context, definitionmodel.ObjectSchema, recordmodel.PolicyChange, principalmodel.Principal) (bool, error) {
		return true, nil
	}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), "customer", "customer-1", map[string]any{"name": "after"}, principal); !errors.Is(err, edgeErr) {
		t.Fatalf("second validation error = %v", err)
	}
	repository = &updateEdgeRepository{found: true, record: baseRecord}
	dependencies = recordUpdateEdgeDependencies(repository)
	dependencies.ApplySelfEffects = func(context.Context, definitionmodel.ObjectSchema, recordmodel.PolicyChange, principalmodel.Principal) (bool, error) {
		return false, nil
	}
	if _, err := NewRecordUpdateApplicationService(dependencies).Update(t.Context(), "customer", "customer-1", map[string]any{"name": "after"}, principal); err != nil {
		t.Fatalf("unchanged self-effect update error = %v", err)
	}

	service := NewRecordUpdateApplicationService(RecordUpdateDependencies{})
	required := definitionmodel.ObjectSchema{Key: "customer", Fields: []definitionmodel.FieldSchema{{Key: "name", Type: "text", Required: true}}}
	if _, err := service.validateCandidate(t.Context(), required, recordmodel.Record{RecordID: "customer-1"}.PolicyChange("update", map[string]any{}, map[string]any{}), map[string]any{}, principal, principal); apperror.CodeOf(err) == "" {
		t.Fatalf("direct candidate validation error = %v", err)
	}
	service.dependencies.CanWrite = nil
	valid := definitionmodel.ObjectSchema{Key: "customer", Fields: []definitionmodel.FieldSchema{{Key: "name", Type: "text"}}}
	if _, err := service.validateCandidate(t.Context(), valid, recordmodel.Record{RecordID: "customer-1"}.PolicyChange("update", map[string]any{}, map[string]any{"name": "ok"}), map[string]any{}, principal, principal); err != nil {
		t.Fatalf("nil write guard validation error = %v", err)
	}

	if apperror.CodeOf(recordUpdateErrorFrom(apperror.KindBadRequest, recordUpdateEmptyCodeError{})) != "backend.bad_request" {
		t.Fatal("empty coded error did not use fallback")
	}
	if appErr := recordUpdateError(apperror.KindBadRequest, "code", nil, " ", "ignored").(*apperror.AppError); appErr.Params != nil {
		t.Fatalf("blank parameter key produced params=%#v", appErr.Params)
	}
}

func TestRecordUpdateRelationValidationOnlyReceivesChangedReferences(t *testing.T) {
	principal := recordUpdateFinalPrincipal()
	object := definitionmodel.ObjectSchema{Key: "sales_order", Fields: []definitionmodel.FieldSchema{
		{Key: "created_by_identity_user_id", Type: "relation"},
		{Key: "status", Type: "select"},
	}}
	var validated map[string]any
	service := NewRecordUpdateApplicationService(RecordUpdateDependencies{
		CanAccessScope: func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record, bool) (bool, error) {
			return true, nil
		},
		PlanRelations: func(_ context.Context, _ definitionmodel.ObjectSchema, data map[string]any, _ principalmodel.Principal) ([]recordmodel.RelatedTargetVersion, error) {
			validated = data
			return nil, nil
		},
	})
	before := map[string]any{"created_by_identity_user_id": "manager_demo", "status": "draft"}
	unchangedRelation := map[string]any{"created_by_identity_user_id": "manager_demo", "status": "paid"}
	if _, err := service.validateCandidate(t.Context(), object, recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", before, unchangedRelation), map[string]any{"status": "paid"}, principal, principal); err != nil {
		t.Fatal(err)
	}
	if len(validated) != 0 {
		t.Fatalf("unchanged relation was revalidated: %#v", validated)
	}

	changedRelation := map[string]any{"created_by_identity_user_id": "other_manager", "status": "paid"}
	if _, err := service.validateCandidate(t.Context(), object, recordmodel.Record{RecordID: "order-1"}.PolicyChange("update", before, changedRelation), map[string]any{"created_by_identity_user_id": "other_manager"}, principal, principal); err != nil {
		t.Fatal(err)
	}
	if got := validated["created_by_identity_user_id"]; got != "other_manager" || len(validated) != 1 {
		t.Fatalf("changed relation validation data=%#v", validated)
	}
}

func TestUpdateChecksNormalizedFinalImageWithoutReplayingSideEffects(t *testing.T) {
	for _, reject := range []bool{false, true} {
		repo := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "r1", Data: map[string]any{"age": float64(10)}}}
		deps := recordUpdateEdgeDependencies(repo)
		before, effects, checks, messages, commits := 0, 0, 0, 0, 0
		repo.onCommit = func() { commits++ }
		deps.RunBefore = func(context.Context, string, string, string, map[string]any, map[string]any, map[string]any, principalmodel.Principal) error {
			before++
			return nil
		}
		deps.ApplySelfEffects = func(_ context.Context, _ definitionmodel.ObjectSchema, change recordmodel.PolicyChange, _ principalmodel.Principal) (bool, error) {
			effects++
			change.Candidate.Data["age"] = "20"
			return true, nil
		}
		denied := errors.New("final value exceeds permitted limit")
		deps.ValidatePolicies = func(_ context.Context, _ definitionmodel.ObjectSchema, change recordmodel.PolicyChange, p principalmodel.Principal) error {
			prev, next := change.Before, change.Candidate.Data
			checks++
			if prev["age"] != float64(10) || p.UserID != "admin" {
				t.Fatal("lost original state or actor")
			}
			if checks == 2 {
				if next["age"] != float64(20) {
					t.Fatalf("not normalized: %#v", next)
				}
				if reject {
					return denied
				}
			}
			return nil
		}
		deps.AfterOutbox = func(context.Context, string, string, map[string]any, recordmodel.Record, principalmodel.Principal) ([]publicationmodel.Message, error) {
			messages++
			return nil, nil
		}
		_, err := NewRecordUpdateApplicationService(deps).Update(t.Context(), "customer", "r1", map[string]any{"age": 15}, recordUpdateFinalPrincipal())
		if checks != 2 || before != 1 || effects != 1 {
			t.Fatalf("checks=%d before=%d effects=%d", checks, before, effects)
		}
		if reject {
			if !errors.Is(err, denied) || messages != 0 || commits != 0 {
				t.Fatalf("denied: err=%v messages=%d commits=%d", err, messages, commits)
			}
		} else if err != nil || messages != 1 || commits != 1 || repo.commit.Record.Data["age"] != float64(20) {
			t.Fatalf("accepted: err=%v messages=%d commits=%d data=%v", err, messages, commits, repo.commit.Record.Data)
		}
	}
}

func TestUpdateRejectsAmbiguousExpectedVersion(t *testing.T) {
	for _, value := range []any{7.5, float64(1 << 53), "7.5", "9223372036854775808"} {
		repo := &updateEdgeRepository{found: true, record: recordmodel.Record{RecordID: "r1", Data: map[string]any{"version": 7}}}
		svc := NewRecordUpdateApplicationService(recordUpdateEdgeDependencies(repo))
		_, err := svc.Update(t.Context(), "customer", "r1", map[string]any{"expected_version": value, "name": "next"}, recordUpdateFinalPrincipal())
		if apperror.CodeOf(err) != "backend.record.expected_version_invalid" || repo.commit.Operation != "" {
			t.Fatalf("expected_version=%v err=%v commit=%s", value, err, repo.commit.Operation)
		}
	}
}
