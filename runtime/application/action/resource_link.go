package action

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

type stagedLink struct {
	grant runtimeext.ActionConnectorCapability
	link  runtimeext.ResourceLink
}

func (e *businessActionExecution) StageResourceLink(grant runtimeext.ActionConnectorCapability, link runtimeext.ResourceLink) error {
	if !e.hasConnectorGrant(grant) || len(e.resourceLinks) >= 64 || e.identity.RecordID != "" && e.identity.RecordID != link.Record {
		return errors.New("resource grant denied")
	}
	link.Actor = e.principal.UserID
	link.Object = e.identity.ObjectKey
	link.Source = e.identity.ExecutionID
	if err := link.Validate(); err != nil {
		return err
	}
	e.resourceLinks = append(e.resourceLinks, stagedLink{grant, link})
	return nil
}
func (e *businessActionExecution) appendResourceLinks(commits []transactionmodel.RecordMutationCommit) error {
	for i, r := range e.resourceLinks {
		found := false
		for n := range commits {
			obj, id, ok := plannedRelationRecordIdentity(commits[n])
			if !ok || obj != r.link.Object || id != r.link.Record {
				continue
			}
			raw, err := json.Marshal(r.link)
			if err != nil {
				return err
			}
			var payload map[string]any
			if err = json.Unmarshal(raw, &payload); err != nil {
				return err
			}
			key := fmt.Sprintf("resource:%s:%d", e.identity.ExecutionID, i)
			commits[n].Outbox = append(commits[n].Outbox, publicationmodel.Message{TenantID: e.tenant.ID, MessageID: key, ConnectorKey: r.grant.ConnectorKey, ConnectionKey: r.grant.ConnectionKey, Operation: runtimeext.ResourceLinkOperation, Payload: payload, DedupKey: key, RequestRef: e.identity.ExecutionID, CreatedBy: e.principal.UserID, RequestFingerprint: r.grant.ContractSHA256})
			found = true
			break
		}
		if !found {
			return errors.New("resource requires committed target mutation")
		}
	}
	return nil
}
