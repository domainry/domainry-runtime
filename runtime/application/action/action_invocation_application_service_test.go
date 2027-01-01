package action

import (
	"context"
	"errors"
	"fmt"
	"testing"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestActionInvocationNormalizationAndProjection(t *testing.T) {
	actor := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "actor-space"}, RequestID: "actor-request"}
	runAs := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "run-as-space"}, RequestID: "run-as-request"}
	normalized := ActionNormalizeInvocation(actionmodel.ActionInvocation{ActionKey: " approve ", ObjectKey: " order ", RecordID: " one ", Actor: actor, RunAs: runAs})
	if normalized.ActionKey != "approve" || normalized.ObjectKey != "order" || normalized.RecordID != "one" || normalized.Principal.TenantID != "run-as-space" || normalized.RequestID != "run-as-request" || normalized.Input == nil || normalized.Source != "" {
		t.Fatalf("normalized=%+v", normalized)
	}
	for _, source := range []actionmodel.ActionSource{ActionSourceHTTP, ActionSourceWorkflow, ActionSourceAutomation, actionmodel.ActionSourceRecordTimer, ActionSourceScheduler, ActionSourceIntegration, ActionSourceAgent, ActionSourceNested, ActionSourceBulk} {
		if !actionSourceValid(source) {
			t.Fatalf("valid source rejected: %q", source)
		}
	}
	if actionSourceValid("") || actionSourceValid("forged") {
		t.Fatal("empty or unknown source accepted")
	}
	recordOutput := ActionRecordInvocationOutput(actionmodel.ActionResult{ActionKey: "approve", Record: recordmodel.Record{RecordID: "one"}, Output: map[string]any{"approved": true}})
	if recordOutput["action_key"] != "approve" || recordOutput["record"] == nil || recordOutput["data"].(map[string]any)["approved"] != true {
		t.Fatalf("record output=%#v", recordOutput)
	}
	objectOutput := ActionObjectInvocationOutput(actionmodel.ActionObjectResult{ActionKey: "create", Output: map[string]any{"ok": true}})
	if objectOutput["action_key"] != "create" || objectOutput["data"] == nil {
		t.Fatalf("object output=%#v", objectOutput)
	}
}

func TestFailedInvocationDropsUncommittedResult(t *testing.T) {
	staged := actionmodel.ActionInvocationResult{
		InvocationID: "review", Source: actionmodel.ActionSourceAgent, Status: "success",
		Record: &actionmodel.ActionResult{RecordID: "one"}, Object: &actionmodel.ActionObjectResult{},
		Output: map[string]any{"created": "one"}, RecordVersions: map[string]string{"one": "v2"},
		OutboxIDs: []string{"message"}, AuditEvent: "order.created", NoStore: true,
		AuditEvidence: map[string]string{"reconcile_external": "provider-receipt"},
	}
	conflict := apperror.New(apperror.KindConflict, recordmodel.RelatedConflictCode, nil, nil)
	got, err := failInvocation(staged, conflict)
	if !errors.Is(err, conflict) || got.Status != "failed" || got.Retryable || got.ErrorCode != recordmodel.RelatedConflictCode ||
		got.InvocationID != staged.InvocationID || got.Source != staged.Source || !got.NoStore || got.AuditEvidence["reconcile_external"] != "provider-receipt" {
		t.Fatalf("missing failure information: %+v %v", got, err)
	}
	if got.Record != nil || got.Object != nil || got.Output != nil || got.RecordVersions != nil || got.OutboxIDs != nil || got.AuditEvent != "" {
		t.Fatalf("failure retained uncommitted data: %+v", got)
	}
}

func TestAggregateInvocationConflictExposesOnlyRule(t *testing.T) {
	const key = "purchase.related_aggregate.open_total"
	conflict := mutation.PolicyConflict(recordmodel.AggregateConflictCode, "purchase", "private-id", key)
	result, err := failInvocation(actionmodel.ActionInvocationResult{}, conflict)
	params := apperror.ParamsOf(err)
	if result.Retryable || result.ErrorCode != recordmodel.AggregateConflictCode || apperror.KindOf(err) != apperror.KindConflict ||
		len(params) != 2 || params["policy"] != key || params["object"] != "purchase" {
		t.Fatalf("unexpected aggregate failure: %+v %v", result, params)
	}
}

func TestActionInvocationFailureContract(t *testing.T) {
	want := &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.action.denied"}
	result, err := failInvocation(actionmodel.ActionInvocationResult{Status: "running"}, want)
	if !errors.Is(err, want) || result.Status != "failed" || result.ErrorCode != "backend.action.denied" || result.Retryable {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	internal := errors.New("internal")
	result, err = failInvocation(actionmodel.ActionInvocationResult{}, internal)
	if !errors.Is(err, internal) || !result.Retryable || result.ErrorCode != "backend.internal" {
		t.Fatalf("result=%+v error=%v", result, err)
	}
}

func TestEveryInvocationSourceUsesTheSameExactActionPermissionBoundary(t *testing.T) {
	action := definitionmodel.ActionSchema{Key: "order.approve", ObjectKey: "order", Kind: "record_update"}
	system := NewSystemOperationCatalog(SystemOperationDescriptor{Key: "record.update", Matches: func(definitionmodel.ActionSchema) bool { return true }, WriteOperation: "update"})
	executor := NewSystemOperationExecutor(system, SystemOperationBinding{Key: "record.update", Handler: func(_ context.Context, invocation actionmodel.ActionInvocation, action definitionmodel.ActionSchema, _ map[string]any) (ActionExecutionResult, error) {
		return ActionExecutionResult{Record: &actionmodel.ActionResult{ActionKey: action.Key, ObjectKey: action.ObjectKey, RecordID: invocation.RecordID}}, nil
	}})
	handlers := runtimeext.NewProjectExtensionRegistry()
	handlers.Freeze()
	service := NewActionApplication(ActionApplicationDependencies{
		Catalog: NewActionCatalog([]definitionmodel.ActionSchema{action}, system, handlers), SystemOperations: executor,
		UnitOfWork: newActionTestUnitOfWork().manager,
		Audit: ActionAudit{BuildSuccess: func(context.Context, definitionmodel.ActionSchema, actionmodel.ActionInvocation, actionmodel.ActionInvocationResult) auditmodel.AuditEvent {
			return auditmodel.AuditEvent{AuditEventID: "audit", Event: "action.executed", Family: auditmodel.EventFamilyBusinessEntity, TenantID: "tenant-a", CreatedAt: "2026-09-02T00:00:00Z"}
		}},
	})
	sources := []actionmodel.ActionSource{ActionSourceHTTP, ActionSourceWorkflow, ActionSourceAutomation, actionmodel.ActionSourceRecordTimer, ActionSourceScheduler, ActionSourceIntegration, ActionSourceAgent, ActionSourceNested, ActionSourceBulk}
	for index, source := range sources {
		t.Run(string(source), func(t *testing.T) {
			invocation := actionmodel.ActionInvocation{ActionKey: action.Key, ObjectKey: action.ObjectKey, RecordID: "order-1", IdempotencyKey: fmt.Sprintf("%s-%d", source, index), Source: ActionSourceHTTP}
			invocation.Principal = actionTestPrincipal()
			if _, err := service.Invoke(t.Context(), source, invocation); apperror.CodeOf(err) != "backend.action.permission_denied" {
				t.Fatalf("missing exact permission error=%v", err)
			}
			invocation.Principal = actionTestPrincipal(action.Key)
			result, err := service.Invoke(t.Context(), source, invocation)
			if err != nil || result.Source != source || result.Record == nil {
				t.Fatalf("result=%+v error=%v", result, err)
			}
		})
	}
}

func TestActionReceiptResultUsesOwnerResultInsteadOfInvocationEnvelope(t *testing.T) {
	record := actionmodel.ActionResult{ActionKey: "order.update", RecordID: "order-1"}
	raw, err := actionReceiptResult(actionmodel.ActionInvocationResult{Record: &record})
	if got, ok := raw.(actionmodel.ActionResult); err != nil || !ok || got.RecordID != "order-1" {
		t.Fatalf("record receipt=%#v", got)
	}
	object := actionmodel.ActionObjectResult{ActionKey: "group_class.book_class", Output: map[string]any{"booking_id": "booking-1"}}
	raw, err = actionReceiptResult(actionmodel.ActionInvocationResult{Object: &object})
	if got, ok := raw.(actionmodel.ActionObjectResult); err != nil || !ok || got.Output["booking_id"] != "booking-1" {
		t.Fatalf("object receipt=%#v", got)
	}
	if _, err := actionReceiptResult(actionmodel.ActionInvocationResult{}); apperror.CodeOf(err) != "backend.action.result_invalid" {
		t.Fatalf("missing owner result error=%v", err)
	}
	if _, err := actionReceiptResult(actionmodel.ActionInvocationResult{Record: &record, Object: &object}); apperror.CodeOf(err) != "backend.action.result_invalid" {
		t.Fatalf("ambiguous owner result error=%v", err)
	}
}
