package action

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordmutation "github.com/domainry/domainry-runtime/runtime/application/recordmutation"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

func TestConditionalUpdateManyIsOneSetCallWithoutPerRecordLookupOrMutation(t *testing.T) {
	listCalls, planCalls := 0, 0
	object := definitionmodel.ObjectSchema{Key: "shift", Fields: []definitionmodel.FieldSchema{{Key: "staff_id", Type: "text"}, {Key: "status", Type: "text"}, {Key: "clock_out", Type: "datetime"}}}
	records := []recordmodel.Record{
		{RecordID: "shift-1", OwnerOrgID: "store-a", UpdatedAt: "v1", Data: map[string]any{"staff_id": "staff-1", "status": "working"}},
		{RecordID: "shift-2", OwnerOrgID: "store-a", UpdatedAt: "v1", Data: map[string]any{"staff_id": "staff-2", "status": "working"}},
	}
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) { return object, key == object.Key },
			ListRecords: func(ctx context.Context, objectKey string, query recordmodel.RecordListQuery, _ principalmodel.Principal) (recordmodel.RecordPageResult, error) {
				listCalls++
				if objectKey != "shift" || query.LockIntent != recordmodel.RecordQueryLockForUpdate || query.Pagination.PageSize() != 2 || query.Pagination.WantsTotal() || query.FilterExpression == nil {
					t.Fatalf("set query=%+v", query)
				}
				if ctx.Value(actionUnitOfWorkTransactionContextKey{}) != true {
					t.Fatal("set query is outside Action transaction")
				}
				return recordmodel.RecordPageResult{Items: records, PageSize: 2}, nil
			},
			PlanConditionalUpdateLockedRecord: func(ctx context.Context, objectKey string, before recordmodel.Record, input transactionmodel.ConditionalUpdateInput, _ principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
				planCalls++
				invocation, ok := recordmutation.MutationInvocationFromContext(ctx)
				if !ok || invocation.ActionResource != "shift" || invocation.ActionOperation != "bulk_clock_out" {
					t.Fatalf("set mutation authorization source=%+v found=%t", invocation, ok)
				}
				updated := before
				updated.UpdatedAt = "v2"
				updated.UpdateBy = "manager"
				updated.Data = map[string]any{"staff_id": before.Data["staff_id"], "status": input.Patch["status"], "clock_out": input.Patch["clock_out"]}
				mutationContext, err := transactionmodel.NewMutationContext(transactionmodel.MutationContextInput{TenantID: "tenant-a", Source: transactionmodel.MutationSourceAction, ActionKey: "shift.bulk_clock_out", ApplicationSchemaRevision: "schema"})
				if err != nil {
					return transactionmodel.MutationPlan{}, recordmodel.Record{}, err
				}
				plan, err := transactionmodel.NewMutationPlan(mutationContext, transactionmodel.RecordMutationCommit{Operation: "update", Object: object, Record: updated}, before.Data)
				return plan, updated, err
			},
		},
		invocation: actionmodel.ActionInvocation{IdempotencyKey: "bulk-1"},
		action: definitionmodel.ActionSchema{Key: "shift.bulk_clock_out", ObjectKey: "shift", EffectSet: &definitionmodel.ActionEffectSet{
			Read:  []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
			Write: []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
		}},
		unitOfWork:   newActionTestUnitOfWork(),
		objectGrants: []runtimeext.ActionObjectCapability{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
	}
	request := runtimeext.ConditionalUpdateManyRequest{
		ObjectKey: "shift", ExpectedCount: 2,
		Filters:       []runtimeext.Filter{{Field: "staff_id", Operator: "in", Values: []any{"staff-1", "staff-2"}}, {Field: "status", Operator: "eq", Value: "working"}},
		Fields:        map[string]any{"status": "finished", "clock_out": "2026-09-06T23:00:00Z"},
		ExactCoverage: runtimeext.ConditionalUpdateManyExactCoverage{Field: "staff_id", ExpectedValues: []any{"staff-1", "staff-2"}},
	}
	result, err := execution.ConditionalUpdateMany(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if listCalls != 1 || planCalls != 2 || result.AffectedCount != 2 || !reflect.DeepEqual(result.RecordIDs, []string{"shift-1", "shift-2"}) {
		t.Fatalf("list=%d plans=%d result=%+v", listCalls, planCalls, result)
	}
	if len(execution.plans) != 0 || len(execution.setCommits) != 1 {
		t.Fatalf("per-record plans=%d set commits=%d", len(execution.plans), len(execution.setCommits))
	}
	commit := execution.setCommits[0]
	if commit.Operation != "conditional_update_many" || commit.SetExpectedAffected != 2 || !reflect.DeepEqual(commit.SetRecordIDs, []string{"shift-1", "shift-2"}) || !reflect.DeepEqual(commit.Record.Data, request.Fields) || commit.SetExactCoverageField != "staff_id" || !reflect.DeepEqual(commit.SetExactCoverageValues, []any{"staff-1", "staff-2"}) {
		t.Fatalf("set commit=%+v", commit)
	}
	execution.unitOfWork.rollBack(t.Context())
}

func TestConditionalUpdateManyRejectsMissingAndDuplicateExactCoverageBeforePlanning(t *testing.T) {
	listCalls, planCalls := 0, 0
	object := definitionmodel.ObjectSchema{Key: "shift", Fields: []definitionmodel.FieldSchema{{Key: "staff_id", Type: "text"}, {Key: "status", Type: "text"}}}
	uowStore := &actionUnitOfWorkStoreProbe{}
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) { return object, key == object.Key },
			ListRecords: func(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error) {
				listCalls++
				return recordmodel.RecordPageResult{Items: []recordmodel.Record{
					{RecordID: "shift-1", Data: map[string]any{"staff_id": "staff-1", "status": "working"}},
					{RecordID: "shift-2", Data: map[string]any{"staff_id": "staff-1", "status": "working"}},
				}}, nil
			},
			PlanConditionalUpdateLockedRecord: func(context.Context, string, recordmodel.Record, transactionmodel.ConditionalUpdateInput, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
				planCalls++
				return transactionmodel.MutationPlan{}, recordmodel.Record{}, nil
			},
		},
		action: definitionmodel.ActionSchema{Key: "shift.bulk_clock_out", ObjectKey: "shift", EffectSet: &definitionmodel.ActionEffectSet{
			Read: []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}}, Write: []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
		}},
		unitOfWork: &actionUnitOfWork{manager: NewActionUnitOfWorkManager(actionruntime.NewActionExecutionRuntime(uowStore)), phases: newActionExecutionPhaseMachine()}, objectGrants: []runtimeext.ActionObjectCapability{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
	}
	request := runtimeext.ConditionalUpdateManyRequest{
		ObjectKey: "shift", ExpectedCount: 2,
		Filters:       []runtimeext.Filter{{Field: "staff_id", Operator: "in", Values: []any{"staff-1", "staff-2"}}},
		Fields:        map[string]any{"status": "finished"},
		ExactCoverage: runtimeext.ConditionalUpdateManyExactCoverage{Field: "staff_id", ExpectedValues: []any{"staff-1", "staff-2"}},
	}
	for _, kind := range []string{"temporal_exclusion", "related_aggregate_invariant", definitionmodel.RelatedAggregateValidation} {
		object.Validations = []definitionmodel.ValidationSchema{{Key: "guard", Type: kind}}
		result, err := execution.ConditionalUpdateMany(t.Context(), request)
		if apperror.CodeOf(err) != "backend.action.conditional_update_many_invariant_unsupported" || result.AffectedCount != 0 || len(execution.setCommits) != 0 || uowStore.beginTransactionCalls != 0 || listCalls != 0 || planCalls != 0 {
			t.Fatalf("%s: result=%+v error=%v", kind, result, err)
		}
	}
	object.Validations = nil
	_, err := execution.ConditionalUpdateMany(t.Context(), request)
	var appError *apperror.AppError
	if !errors.As(err, &appError) || appError.Code != "backend.action.conditional_update_many_coverage_mismatch" {
		t.Fatalf("coverage mismatch error=%v", err)
	}
	if listCalls != 1 || planCalls != 0 || len(execution.setCommits) != 0 {
		t.Fatalf("list=%d plans=%d commits=%d", listCalls, planCalls, len(execution.setCommits))
	}
	execution.unitOfWork.rollBack(t.Context())
	if uowStore.beginTransactionCalls != 1 || uowStore.rollbackCalls != 1 || len(uowStore.commits) != 0 {
		t.Fatalf("transaction begins=%d rollbacks=%d commits=%d", uowStore.beginTransactionCalls, uowStore.rollbackCalls, len(uowStore.commits))
	}
}

func TestConditionalUpdateManyRejectsDuplicateExpectedCoverageBeforeDatabase(t *testing.T) {
	object := definitionmodel.ObjectSchema{Key: "shift", Fields: []definitionmodel.FieldSchema{{Key: "staff_id", Type: "text"}}}
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{
			ObjectForKey: func(string) (definitionmodel.ObjectSchema, bool) { return object, true },
			ListRecords: func(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error) {
				t.Fatal("duplicate expected coverage reached database")
				return recordmodel.RecordPageResult{}, nil
			},
			PlanConditionalUpdateLockedRecord: func(context.Context, string, recordmodel.Record, transactionmodel.ConditionalUpdateInput, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error) {
				return transactionmodel.MutationPlan{}, recordmodel.Record{}, nil
			},
		},
		action:     definitionmodel.ActionSchema{EffectSet: &definitionmodel.ActionEffectSet{Read: []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}}, Write: []definitionmodel.ActionObjectEffect{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}}}},
		unitOfWork: newActionTestUnitOfWork(), objectGrants: []runtimeext.ActionObjectCapability{{ObjectKey: "shift", Operations: []string{"conditional_update_many"}}},
	}
	request := runtimeext.ConditionalUpdateManyRequest{ObjectKey: "shift", ExpectedCount: 2, Filters: []runtimeext.Filter{{Field: "staff_id", Operator: "in", Values: []any{"staff-1"}}}, Fields: map[string]any{"status": "finished"}, ExactCoverage: runtimeext.ConditionalUpdateManyExactCoverage{Field: "staff_id", ExpectedValues: []any{"staff-1", "staff-1"}}}
	_, err := execution.ConditionalUpdateMany(t.Context(), request)
	var appError *apperror.AppError
	if !errors.As(err, &appError) || appError.Code != "backend.action.conditional_update_many_coverage_invalid" {
		t.Fatalf("duplicate expected coverage error=%v", err)
	}
}
