package publicationhandoff

import (
	"context"
	"strings"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type originFixture struct {
	publicationRepositoryProbe
	inv     integrationsdk.Invocation
	message publicationmodel.Message
	cmd     operationsmodel.OperationsCommand
	row     recordmodel.Record
}

func (f *originFixture) GetInvocation(_ context.Context, tenant, id string) (integrationsdk.Invocation, error) {
	return f.inv, nil
}
func (f *originFixture) GetInvocationHandoff(_ context.Context, tenant, id string) (publicationmodel.Message, bool, error) {
	return f.message, true, nil
}
func (f *originFixture) GetOperationsReceipt(_ context.Context, scope operationsmodel.OperationsScope, id string) (operationsmodel.OperationsReceipt, bool, error) {
	return operationsmodel.OperationsReceipt{Command: f.cmd}, true, nil
}
func (f *originFixture) GetRecord(_ context.Context, obj, id string, p principalmodel.Principal) (recordmodel.Record, error) {
	return f.row, nil
}
func TestInvocationOrigin(t *testing.T) {
	id := "intinv_" + strings.Repeat("a", 32)
	exec := "op_" + strings.Repeat("b", 32)
	user := func(permissions ...string) principalmodel.Principal {
		return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-a", UserID: "user-a"}}, accessfixture.Bundle{Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, identitysdk.DataScopeAll)})
	}
	p := user("integration.invocations.list", "pitch.read", "pitch.invite")
	fixture := func() *originFixture {
		return &originFixture{
			inv:     integrationsdk.Invocation{TenantID: "tenant-a", InvocationID: id, ConnectorKey: "email", ConnectionKey: "letters", Operation: "send_email", Metadata: map[string]any{"kind": "development-capture-v1"}},
			message: publicationmodel.Message{MessageID: "durable_intent:" + exec + ":0", CreatedBy: "user-a", TenantID: "tenant-a", ConnectorKey: "email", ConnectionKey: "letters", Operation: "send_email", ResponseRef: id, RequestRef: exec, Status: "accepted"},
			cmd:     operationsmodel.OperationsCommand{OperationID: exec, Owner: "action", Kind: "action.execution", Status: "succeeded", RequestedBy: "user-a", ActionKey: "pitch.invite", Scope: operationsmodel.OperationsScope{TenantID: "tenant-a", ResourceType: "pitch", ResourceID: "p1"}},
			row:     recordmodel.Record{RecordID: "p1", TenantID: "tenant-a"},
		}
	}
	check := func(f *originFixture, p principalmodel.Principal, ok bool) {
		t.Helper()
		s := NewPublicationHandoffApplicationService(Dependencies{Repository: f, Records: f, Invocations: f, Executions: f})
		got, err := s.InvocationOrigin(t.Context(), id, p)
		if ok {
			if err != nil || got.RecordID != "p1" || got.ActionKey != "pitch.invite" || got.InvocationID != id || got.ExecutionID != exec {
				t.Fatalf("%+v %v", got, err)
			}
		} else if err == nil || got != (publicationmodel.InvocationOrigin{}) {
			t.Fatalf("unexpected disclosure: %+v", got)
		}
	}
	check(fixture(), p, true)
	missingTenant := p
	missingTenant.TenantID = ""
	check(fixture(), missingTenant, false)
	for _, kind := range []string{"operation-v1", "development-capture-v1"} {
		f := fixture()
		f.message = publicationmodel.Message{}
		f.inv.Metadata = map[string]any{"kind": kind, "source": map[string]any{"execution_id": exec}}
		check(f, p, true)
		f.inv.Metadata["source"] = map[string]any{"execution_id": exec, "record_id": true}
		check(f, p, false)
		f.inv.Metadata["source"] = map[string]any{"execution_id": exec, "object_key": "pitch", "record_id": "other"}
		check(f, p, false)
	}
	check(fixture(), user("pitch.read", "pitch.invite"), false)
	check(fixture(), user("integration.invocations.list", "pitch.read"), false)
	check(fixture(), user("integration.invocations.list", "pitch.invite"), false)
	for name, change := range map[string]func(*originFixture){
		"tenant":               func(f *originFixture) { f.inv.TenantID = "tenant-b" },
		"handoff tenant":       func(f *originFixture) { f.message.TenantID = "tenant-b" },
		"record tenant":        func(f *originFixture) { f.row.TenantID = "tenant-b" },
		"actor":                func(f *originFixture) { f.cmd.RequestedBy = "user-b" },
		"handoff actor":        func(f *originFixture) { f.message.CreatedBy = "user-b" },
		"not committed":        func(f *originFixture) { f.cmd.Status = "failed" },
		"unrelated connection": func(f *originFixture) { f.inv.ConnectionKey = "sales" },
		"unrelated resource":   func(f *originFixture) { f.inv.RecordID = "p2" },
		"expired":              func(f *originFixture) { f.inv.Metadata["expired"] = true },
		"scope":                func(f *originFixture) { f.cmd.Scope.TenantID = "tenant-b" },
		"deleted":              func(f *originFixture) { f.row.Deleted = true },
		"not visible":          func(f *originFixture) { f.row = recordmodel.Record{} },
		"untrusted": func(f *originFixture) {
			f.message.MessageID = "other"
			f.inv.Metadata["request"] = map[string]any{"execution_id": exec}
		},
	} {
		t.Run(name, func(t *testing.T) { f := fixture(); change(f); check(f, p, false) })
	}
}
