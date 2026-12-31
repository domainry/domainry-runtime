package record

import (
	"context"
	"fmt"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// FirstClaimCandidate always requires the host's locking transaction. The
// complete row stays inside Runtime so the existing update planner can check
// invariants without projecting hidden columns into a project Handler.
func (s *RecordApplicationService) FirstClaimCandidate(ctx context.Context, actor principalmodel.Principal, action definitionmodel.ActionSchema, grant definitionmodel.OrderedClaim) (recordmodel.Record, bool, error) {
	if err := recordAuthorizeCommand(actor); err != nil {
		return recordmodel.Record{}, false, err
	}
	scope, err := s.queryPolicy.ClaimScope(actor, action, grant)
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	q, err := scope.First()
	if err != nil {
		return recordmodel.Record{}, false, err
	}
	page, err := s.Repository().ListRecords(ctx, actor.TenantID, scope.Object, q)
	if err != nil || len(page.Items) == 0 {
		return recordmodel.Record{}, false, err
	}
	row := page.Items[0]
	status, _ := row.Data[grant.StatusField].(string)
	if row.RecordID == "" || row.Deleted || !grant.AllowsTransition(grant.StatusField, status, grant.ClaimedStatus) ||
		grant.QueueField != "" && row.Data[grant.QueueField] != grant.QueueValue {
		return recordmodel.Record{}, false, fmt.Errorf("invalid ordered claim candidate")
	}
	return row, true, nil
}

func (s *RecordApplicationService) ClaimReceiptAllowed(ctx context.Context, actor principalmodel.Principal, action definitionmodel.ActionSchema, grant definitionmodel.OrderedClaim, id string) (bool, error) {
	if err := recordAuthorizeQuery(actor); err != nil {
		return false, err
	}
	scope, err := s.queryPolicy.ClaimScope(actor, action, grant)
	if err != nil {
		return false, err
	}
	if id == "" {
		return true, nil
	}
	q, err := scope.Receipt(id)
	if err != nil {
		return false, err
	}
	page, err := s.Repository().ListRecords(ctx, actor.TenantID, scope.Object, q)
	if err != nil {
		return false, err
	}
	return len(page.Items) == 1 && page.Items[0].RecordID == id, nil
}
