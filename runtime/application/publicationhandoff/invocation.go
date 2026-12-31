package publicationhandoff

import (
	"context"
	"strconv"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type ExecutionReader interface {
	GetOperationsReceipt(context.Context, operationsmodel.OperationsScope, string) (operationsmodel.OperationsReceipt, bool, error)
}
type InvocationReader interface {
	GetInvocation(context.Context, string, string) (integrationsdk.Invocation, error)
}
type RecordReader interface {
	GetRecord(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error)
}
type invocationHandoffReader interface {
	GetInvocationHandoff(context.Context, string, string) (publicationmodel.Message, bool, error)
}

// InvocationOrigin is resolved at inspection time. Never cache the caller's
// data access decision or copy the record or provider payload to the console.
func (s *PublicationHandoffApplicationService) InvocationOrigin(ctx context.Context, id string, p principalmodel.Principal) (publicationmodel.InvocationOrigin, error) {
	var zero publicationmodel.InvocationOrigin
	missing := apperror.New(apperror.KindNotFound, "backend.runtime.publication.handoff_not_found", nil, nil)
	if p.UserID == "" || p.TenantID == "" || !p.HasPermission("integration.invocations.list") || entityid.Validate("intinv", id) != nil || s.invocations == nil || s.executions == nil || s.records == nil {
		return zero, missing
	}
	inv, err := s.invocations.GetInvocation(ctx, p.TenantID, id)
	if err != nil || inv.TenantID != p.TenantID || inv.InvocationID != id || inv.ConnectionKey == "" || inv.Metadata["expired"] == true {
		return zero, missing
	}
	var source integrationsdk.InvocationSource
	if inv.Metadata["kind"] == "operation-v1" || inv.Metadata["kind"] == "development-capture-v1" {
		if raw, ok := inv.Metadata["source"]; ok {
			obj, ok := raw.(map[string]any)
			if !ok {
				return zero, missing
			}
			for _, key := range []string{"object_key", "record_id"} {
				if value, exists := obj[key]; exists {
					if _, valid := value.(string); !valid {
						return zero, missing
					}
				}
			}
			source.ExecutionID, _ = obj["execution_id"].(string)
			source.ObjectKey, _ = obj["object_key"].(string)
			source.RecordID, _ = obj["record_id"].(string)
			if source.Validate() != nil || source.ExecutionID == "" {
				return zero, missing
			}
		}
	}
	if source.ExecutionID == "" {
		reader, ok := s.repository.(invocationHandoffReader)
		if !ok {
			return zero, missing
		}
		m, found, e := reader.GetInvocationHandoff(ctx, p.TenantID, id)
		if e != nil || !found || m.TenantID != p.TenantID || m.CreatedBy != p.UserID || m.Status != "accepted" || m.ResponseRef != id || m.ConnectorKey != inv.ConnectorKey || m.ConnectionKey != inv.ConnectionKey || m.Operation != inv.Operation {
			return zero, missing
		}
		suffix, ok := strings.CutPrefix(m.MessageID, "durable_intent:"+m.RequestRef+":")
		index, e := strconv.ParseUint(suffix, 10, 32)
		if !ok || e != nil || strconv.FormatUint(index, 10) != suffix {
			return zero, missing
		}
		source.ExecutionID = m.RequestRef
	}
	if entityid.Validate("op", source.ExecutionID) != nil {
		return zero, missing
	}
	receipt, found, err := s.executions.GetOperationsReceipt(ctx, operationsmodel.OperationsScope{TenantID: p.TenantID}, source.ExecutionID)
	cmd := receipt.Command
	obj, record := cmd.Scope.ResourceType, cmd.Scope.ResourceID
	if err != nil || !found || cmd.OperationID != source.ExecutionID || cmd.Scope.TenantID != p.TenantID || cmd.RequestedBy != p.UserID || cmd.Owner != "action" || cmd.Kind != "action.execution" || cmd.Status != operationsmodel.OperationsStatusSucceeded || obj == "" || record == "" || !p.HasPermission(cmd.ActionKey) || !p.HasPermission(obj+".read") {
		return zero, missing
	}
	if inv.ObjectKey != "" && inv.ObjectKey != obj || inv.RecordID != "" && inv.RecordID != record || source.ObjectKey != "" && source.ObjectKey != obj || source.RecordID != "" && source.RecordID != record {
		return zero, missing
	}
	row, err := s.records.GetRecord(ctx, obj, record, p)
	if err != nil || row.RecordID != record || row.TenantID != p.TenantID || row.Deleted {
		return zero, missing
	}
	return publicationmodel.InvocationOrigin{InvocationID: id, ExecutionID: cmd.OperationID, ActionKey: cmd.ActionKey, ObjectKey: obj, RecordID: record, ConnectionKey: inv.ConnectionKey, Operation: inv.Operation}, nil
}
