package action

import (
	"context"
	"strings"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityevaluator "github.com/domainry/domainry-identity-sdk/authorization/evaluator"
	auditcontract "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func (s *ActionApplicationService) projectExecutionResult(ctx context.Context, action definitionmodel.ActionSchema, principal principalmodel.Principal, executed ActionExecutionResult) (ActionExecutionResult, error) {
	if executed.Record != nil {
		if s.dependencies.ProjectRecord != nil {
			projected, err := s.dependencies.ProjectRecord(ctx, principal, executed.Record.ObjectKey, executed.Record.Record)
			if err != nil {
				return ActionExecutionResult{}, err
			}
			executed.Record.Record = projected
		}
		if s.dependencies.ProjectOutput != nil {
			projected, err := s.dependencies.ProjectOutput(ctx, principal, action, executed.Record.Output)
			if err != nil {
				return ActionExecutionResult{}, err
			}
			executed.Record.Output = projected
		}
	}
	if executed.Object != nil && s.dependencies.ProjectOutput != nil {
		projected, err := s.dependencies.ProjectOutput(ctx, principal, action, executed.Object.Output)
		if err != nil {
			return ActionExecutionResult{}, err
		}
		executed.Object.Output = projected
	}
	return executed, nil
}

// Display text is projected for one caller at one point in time. A Handler
// may embed it anywhere in its output. Persist only the execution receipt and
// affected record references so replay cannot disclose previously visible data.
func displayReceipt(result actionmodel.ActionInvocationResult) actionmodel.ActionInvocationResult {
	if result.Record != nil {
		receipt := *result.Record
		receipt.Record = recordmodel.Record{RecordID: receipt.RecordID}
		receipt.Output = nil
		result.Record = &receipt
		result.Output = ActionRecordInvocationOutput(receipt)
	}
	if result.Object != nil {
		receipt := *result.Object
		receipt.Output = nil
		result.Object = &receipt
		result.Output = ActionObjectInvocationOutput(receipt)
	}
	return result
}

func actionReceiptResult(result actionmodel.ActionInvocationResult) (any, error) {
	if (result.Record == nil) == (result.Object == nil) {
		return nil, apperror.New(apperror.KindInternal, "backend.action.result_invalid", nil, nil)
	}
	if result.Record != nil {
		return *result.Record, nil
	}
	return *result.Object, nil
}

func (s *ActionApplicationService) failOwnedInvocation(ctx context.Context, unitOfWork *actionUnitOfWork, result actionmodel.ActionInvocationResult, invocationErr error, audits []auditmodel.AuditEvent) (actionmodel.ActionInvocationResult, error) {
	unknownCommit := mutation.IsTransactionCommitUnknown(invocationErr)
	refs := unitOfWork.reconciliationRefs()
	if refs != "" {
		if result.AuditEvidence == nil {
			result.AuditEvidence = map[string]string{}
		}
		result.AuditEvidence["reconcile_external"] = refs
		invocationErr = apperror.New(apperror.KindConflict, "backend.action.external_reconciliation_required", invocationErr, nil)
	}
	failed, normalized := failInvocation(result, invocationErr)
	if unitOfWork == nil || unknownCommit {
		return failed, normalized
	}
	if err := unitOfWork.fail(ctx, failed, normalized, audits); err != nil {
		if refs != "" {
			return failed, normalized
		}
		return failInvocation(result, err)
	}
	return failed, normalized
}

func buildActionSuccessAudit(ctx context.Context, action definitionmodel.ActionSchema, invocation actionmodel.ActionInvocation, result actionmodel.ActionInvocationResult) auditmodel.AuditEvent {
	event := definitionmodel.EffectiveActionAuditEvent(action)
	return auditcontract.AuditBuildEvent(ctx, event, action.ObjectKey, invocation.RecordID, invocation.Principal, "Executed action "+action.Key, nil, nil, map[string]any{"action_key": action.Key, "owner_source": invocation.Source, "result": "success", "reason": "action_completed", "status": result.Status})
}

func buildActionFailureAudits(ctx context.Context, action definitionmodel.ActionSchema, invocation actionmodel.ActionInvocation, result actionmodel.ActionInvocationResult, failure error) []auditmodel.AuditEvent {
	failed, normalized := failInvocation(result, failure)
	if failed.Retryable {
		return nil
	}
	code := strings.TrimSpace(apperror.CodeOf(normalized))
	resultValue := "failed"
	if apperror.KindOf(normalized) == apperror.KindForbidden {
		resultValue = "denied"
	}
	events := []auditmodel.AuditEvent{auditcontract.AuditBuildEvent(ctx, "action_execution_failed", action.ObjectKey, invocation.RecordID, invocation.Principal, "Action execution failed", nil, nil, map[string]any{
		"action_key": action.Key, "owner_source": invocation.Source, "result": resultValue, "reason": code, "error_code": code, "status": "failed",
	})}
	if apperror.CodeOf(normalized) != "backend.record.not_found" {
		return events
	}
	params := apperror.ParamsOf(failure)
	objectKey := strings.TrimSpace(params["object_key"])
	recordID := strings.TrimSpace(params["record_id"])
	if objectKey == "" {
		objectKey = strings.TrimSpace(action.ObjectKey)
	}
	if recordID == "" {
		recordID = strings.TrimSpace(invocation.RecordID)
	}
	if !invocation.Principal.Known {
		return events
	}
	if invocation.Principal.AccessBundle == nil {
		return events
	}
	auditDenial, err := identityevaluator.AuditDenialRequired(
		*invocation.Principal.AccessBundle,
		identitysdk.ResourceType(objectKey),
		identitysdk.Action(actionpolicy.ActionName(action)),
		invocation.Principal.AuthorizationEvaluationTime(),
	)
	if err != nil || !auditDenial {
		return events
	}
	event := auditcontract.AuditBuildEvent(ctx, "data_scope_access_denied", objectKey, recordID, invocation.Principal, "Data scope access denied", nil, nil, map[string]any{
		"action":       "read_detail",
		"action_key":   action.Key,
		"decision":     "denied",
		"owner_source": invocation.Source,
		"status":       "failed",
		"result":       "denied",
		"reason":       "backend.record.not_found",
		"error_code":   "backend.record.not_found",
	})
	return append(events, event)
}
