package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const businessResourceProject = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},"objects":{"purchase":{"name":"Purchase","fields":{"number":"text!","note":"text"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`

type businessResourceAction struct{}

// Even explicitly declared project fields cannot change execution identity.
type resourceReferenceInput struct {
	RuntimeID     string `json:"runtime_id,omitempty"`
	TenantID      string `json:"tenant_id,omitempty"`
	ApplicationID string `json:"application_id,omitempty"`
	ActorID       string `json:"actor_id,omitempty"`
}

func (businessResourceAction) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "purchase.reference", ObjectKey: "purchase", Kind: runtimeext.HandlerKindRecordOperation,
		InputType: runtimeext.TypeIdentity[resourceReferenceInput](), OutputType: "example.com/orders.ReferenceOutput", HandlerRevision: "1",
		PayloadFields:      runtimeext.TypedPayloadFields[resourceReferenceInput](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityGet}}},
	}
}

func (businessResourceAction) Invoke(ctx context.Context, execution runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	resource, err := runtimeext.CurrentBusinessResource(execution)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{
		"runtime_id":     resource.RuntimeID,
		"tenant_id":      resource.TenantID,
		"application_id": resource.ApplicationID,
		"actor_id":       resource.ActorID,
		"role_key":       resource.RoleKey,
		"object_key":     resource.ObjectKey,
		"record_id":      resource.RecordID,
	})
}

func businessResourceActor(object definitionmodel.ObjectSchema, tenant string) principalmodel.Principal {
	bundle := accessfixture.Bundle{
		Key:          "worker",
		Permissions:  []string{"purchase.reference", "purchase.read", "purchase.create", "purchase.update"},
		DataPolicies: accessfixture.DataPoliciesForPermissions([]string{"purchase.reference", "purchase.read", "purchase.create", "purchase.update"}, "all"),
	}
	for _, field := range object.Fields {
		bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: object.Key, FieldKey: field.Key, Read: true, Write: true})
	}
	return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{
		Known: true, TenantID: tenant, UserID: "user-1", RoleKey: bundle.Key, OrgID: "sales",
	}}, bundle)
}

func TestProjectBusinessResourceComesFromRuntimeActionScope(t *testing.T) {
	app, objects := projectApplicationFixture(t, businessResourceProject, runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{businessResourceAction{}},
	})
	f := projectWriterFixture(t, app, objects, runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{businessResourceAction{}}})
	id := f.create("purchase", map[string]any{"number": "PO-001", "note": "original"})

	result, err := app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "purchase", RecordID: id, ActionKey: "purchase.reference", Principal: f.user,
		IdempotencyKey: "resource-reference-1", Input: map[string]any{
			"runtime_id": "spoofed-runtime", "tenant_id": "tenant-secondary", "application_id": "spoofed-app", "actor_id": "spoofed-user",
		},
	})
	if err != nil {
		t.Fatalf("resource reference action error=%v code=%s", err, apperror.CodeOf(err))
	}
	data, ok := result.Output["data"].(map[string]any)
	if !ok {
		t.Fatalf("resource reference output=%#v", result.Output)
	}
	for key, want := range map[string]string{
		"runtime_id": "runtime-testkit", "tenant_id": "tenant-primary", "application_id": "orders",
		"actor_id": "clerk", "role_key": "project_writer", "object_key": "purchase", "record_id": id,
	} {
		if got := data[key]; got != want {
			t.Fatalf("trusted resource field %s=%v, want %q, output=%#v", key, got, want, data)
		}
	}

	other := projectWriteFixture{t: t, app: app, user: businessResourceActor(objects[0], "tenant-secondary")}
	_, err = app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "purchase", RecordID: id, ActionKey: "purchase.reference", Principal: other.user,
		IdempotencyKey: "resource-reference-cross-tenant", Input: map[string]any{},
	})
	if err == nil || (apperror.KindOf(err) != apperror.KindForbidden && apperror.CodeOf(err) != runtimeext.ErrorCodeRecordNotFound) {
		t.Fatalf("cross-tenant resource reference was not denied: %v code=%s", err, apperror.CodeOf(err))
	}
}
