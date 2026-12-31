package runtimeext

import (
	"context"
	"strings"
	"testing"
)

type businessResourceExecutionStub struct{ resource BusinessResource }

func (stub businessResourceExecutionStub) BusinessResource() BusinessResource { return stub.resource }

func (businessResourceExecutionStub) Identity() ExecutionIdentity {
	return ExecutionIdentity{ExecutionID: "execution-1", ActionKey: "purchase.read"}
}
func (businessResourceExecutionStub) Principal() Principal {
	return Principal{UserID: "user-1", RoleKey: "buyer"}
}
func (businessResourceExecutionStub) Tenant() Tenant        { return Tenant{ID: "tenant-1"} }
func (businessResourceExecutionStub) Phase() ExecutionPhase { return ExecutionPhaseWriting }
func (businessResourceExecutionStub) QueryRecords(context.Context, RecordQuery) (RecordQueryResult, error) {
	return RecordQueryResult{}, nil
}
func (businessResourceExecutionStub) ApplyRecordMutation(context.Context, RecordMutation) (RecordMutationResult, error) {
	return RecordMutationResult{}, nil
}
func (businessResourceExecutionStub) StageDurableIntent(context.Context, DurableIntent) (DurableIntentReceipt, error) {
	return DurableIntentReceipt{}, nil
}
func (businessResourceExecutionStub) AcquireSynchronousConnectorCall(ActionConnectorCapability) (SynchronousConnectorCallLease, error) {
	return nil, nil
}

func TestCurrentBusinessResourceAcceptsRuntimeOwnedScope(t *testing.T) {
	resource, err := CurrentBusinessResource(businessResourceExecutionStub{resource: BusinessResource{
		RuntimeID: "runtime-1", TenantID: "tenant-1", ApplicationID: "app-1", ActorID: "user-1",
		RoleKey: "buyer", ObjectKey: "purchase_order", RecordID: "record-1",
	}})
	if err != nil || !resource.Valid() || resource.TenantID != "tenant-1" || resource.RecordID != "record-1" {
		t.Fatalf("resource=%#v err=%v", resource, err)
	}
}

func TestCurrentBusinessResourceRejectsMissingOptionalCapabilityAndInvalidScope(t *testing.T) {
	if _, err := CurrentBusinessResource(actionExecutionStub{}); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatalf("missing provider error=%v", err)
	}
	invalid := businessResourceExecutionStub{resource: BusinessResource{RuntimeID: "runtime-1", TenantID: "tenant-1"}}
	if _, err := CurrentBusinessResource(invalid); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("invalid resource error=%v", err)
	}
}

type actionExecutionStub struct{}

func (actionExecutionStub) Identity() ExecutionIdentity {
	return ExecutionIdentity{ExecutionID: "execution-1", ActionKey: "purchase.read"}
}
func (actionExecutionStub) Principal() Principal {
	return Principal{UserID: "user-1", RoleKey: "buyer"}
}
func (actionExecutionStub) Tenant() Tenant        { return Tenant{ID: "tenant-1"} }
func (actionExecutionStub) Phase() ExecutionPhase { return ExecutionPhaseWriting }
func (actionExecutionStub) QueryRecords(context.Context, RecordQuery) (RecordQueryResult, error) {
	return RecordQueryResult{}, nil
}
func (actionExecutionStub) ApplyRecordMutation(context.Context, RecordMutation) (RecordMutationResult, error) {
	return RecordMutationResult{}, nil
}
func (actionExecutionStub) StageDurableIntent(context.Context, DurableIntent) (DurableIntentReceipt, error) {
	return DurableIntentReceipt{}, nil
}
func (actionExecutionStub) AcquireSynchronousConnectorCall(ActionConnectorCapability) (SynchronousConnectorCallLease, error) {
	return nil, nil
}
