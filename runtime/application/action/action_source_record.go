package action

import (
	"context"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func requiresSourceRecord(action definitionmodel.ActionSchema) bool {
	return len(action.Preconditions) != 0 || actionmodel.ActionApprovalRequired(action)
}

// A replay has already returned its receipt. For a new command, guard the
// exact invocation row before project code can produce any effect. Keep the
// lock through commit without granting the Handler an extra read capability.
func (e *businessActionExecution) checkSourceRecord(ctx context.Context) error {
	if !requiresSourceRecord(e.action) {
		return nil
	}
	in := e.invocation
	if in.RecordID == "" || !actionpolicy.ActionIsRecordKind(e.action.Kind) {
		return actionpolicy.ActionPreconditionFailedError()
	}
	if e.dependencies.GetRecordForUpdate == nil || e.dependencies.ActionScopeAllows == nil {
		return missingExecutorPort("action_source_record")
	}
	tx, err := e.unitOfWork.beginRecordCheck(ctx)
	if err != nil {
		return err
	}
	row, err := e.dependencies.GetRecordForUpdate(tx, e.action.ObjectKey, in.RecordID, in.Principal)
	if err != nil {
		return err
	}
	allowed, err := e.dependencies.ActionScopeAllows(tx, in.Principal, e.action, in.RecordID)
	if err != nil {
		return err
	}
	if !allowed || row.RecordID != in.RecordID || row.TenantID != in.Principal.TenantID || row.Deleted {
		return apperror.New(apperror.KindForbidden, "backend.action.permission_denied", nil, nil)
	}
	if actionmodel.ActionApprovalRequired(e.action) {
		if !in.AssuranceValidated || in.AssuranceEvidence["grant_id"] == "" {
			return apperror.New(apperror.KindForbidden, "backend.action.assurance_required", nil, nil)
		}
		if err := actionpolicy.ActionValidateMakerChecker(e.action, row, in.Principal); err != nil {
			return err
		}
		// The approval may have become stale between grant consumption and
		// obtaining the lock. Compare the current pair again on this row.
		if e.action.AssurancePolicy.Requires(definitionmodel.ActionAssuranceWorkflowApproval) &&
			!actionpolicy.ActionApprovalMatches(e.action.AssurancePolicy, row, in.AssuranceEvidence["approval_version"], in.AssuranceEvidence["approval_hash"]) {
			return apperror.New(apperror.KindConflict, "backend.action.assurance_approval_stale", nil, nil)
		}
	}
	if len(e.action.Preconditions) == 0 {
		return nil
	}
	zone, err := time.LoadLocation(e.applicationTimeZone)
	if err != nil {
		return err
	}
	return actionpolicy.ActionCheckPreconditions(e.action, row.Data, time.Now().In(zone))
}
