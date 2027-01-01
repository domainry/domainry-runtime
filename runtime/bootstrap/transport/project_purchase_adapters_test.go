package transport_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	"github.com/domainry/domainry-runtime/runtime/application/dispatch"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/transport"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

func purchaseAdapterApplications(t *testing.T) (composition.RuntimeApplications, identitysdk.Binding) {
	t.Helper()
	ext, err := procurement.Extensions(nil)
	if err != nil {
		t.Fatal(err)
	}
	// Grant both operations so the denials reach the business boundary.
	reads := []identitysdk.FieldPolicy{
		{Resource: "purchase", Field: "*", Read: true},
		{Resource: "purchase_line", Field: "*", Read: true},
	}
	roles := []testkit.IdentityFixtureRole{
		{Key: "manager", Permissions: []string{"purchase.approve", "purchase.read", "purchase_line.read"}, FieldPolicies: reads},
		{Key: "buyer", Permissions: []string{"purchase.open_draft", "purchase.read", "purchase_line.read"}, FieldPolicies: reads},
		{Key: "purchase_job", Audience: "service", AssignmentMode: "system_managed", Permissions: []string{"purchase.open_draft", "purchase.approve", "purchase.read", "purchase_line.read"}, FieldPolicies: reads},
	}
	definitions := []schedulersdk.Definition{
		{Key: "draft", Target: schedulersdk.TargetRef{Owner: "business_action", Operation: "purchase.open_draft", ObjectKey: "purchase", RunAsRole: "purchase_job"}},
		{Key: "approve", Target: schedulersdk.TargetRef{Owner: "business_action", Operation: "purchase.approve", ObjectKey: "purchase", RunAsRole: "purchase_job"}},
	}
	return adapterApplications(t, procurement.Model(), ext, roles, definitions)
}

func adapterApplications(t *testing.T, source string, ext runtimeext.ProjectExtensions, roles []testkit.IdentityFixtureRole, definitions []schedulersdk.Definition) (composition.RuntimeApplications, identitysdk.Binding) {
	t.Helper()
	host := newAdapterHost(t, source, ext, roles, definitions)
	return host.app, host.identity
}

type adapterHost struct {
	app      composition.RuntimeApplications
	identity identitysdk.Binding
	store    *persistence.RuntimeStore
	objects  []schema.ObjectSchema
}

func newAdapterHost(t *testing.T, source string, ext runtimeext.ProjectExtensions, roles []testkit.IdentityFixtureRole, definitions []schedulersdk.Definition) adapterHost {
	t.Helper()
	return adapterHostWithProviders(t, source, ext, testkit.IdentityFixtureConfig{Roles: roles}, definitions, nil)
}

func adapterHostWithProviders(t *testing.T, source string, ext runtimeext.ProjectExtensions, identities testkit.IdentityFixtureConfig, definitions []schedulersdk.Definition, providers *recordapplication.DataExchangeProviders) adapterHost {
	t.Helper()
	ctx := t.Context()
	model, err := projectmodel.Decode([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ext); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, handler := range ext.BusinessHandlers {
		if handler.Descriptor().RecordTimer != nil {
			compiled.Objects = append(compiled.Objects, recordtimerprojection.RecordTimerSystemObjects()...)
			break
		}
	}
	store, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "project.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	key := identitysdk.ApplicationKey(compiled.ProjectKey)
	identity, err := testkit.NewIdentityFactory(identities).Open(ctx, identitysdk.ApplicationRef{TenantID: "tenant-primary", ApplicationKey: key})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = identity.Close(context.WithoutCancel(ctx)) })
	app := testkit.NewRuntimeServices(ctx, testkit.RuntimeServicesConfig{
		ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: compiled.Objects, ProjectExtensions: registry, Store: store,
		IdentityPrincipals: identity.Principals(), IdentityProjection: identity.Projection(),
		DataExchangeProviders: providers,
	}).Applications()
	if err := app.Workflows.ConfigureWorkflowWorkloadIdentity(identity, identitysdk.ApplicationScope{TenantID: "tenant-primary", ApplicationKey: key}); err != nil {
		t.Fatal(err)
	}
	bindings, err := composition.SchedulerBusinessActionWorkloadBindings(definitions)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Workflows.ReplaceManagedWorkloadBindings(bindings); err != nil {
		t.Fatal(err)
	}
	if err := app.Workflows.SynchronizeManagedWorkloadBindings(ctx); err != nil {
		t.Fatal(err)
	}
	return adapterHost{app: app, identity: identity, store: store, objects: compiled.Objects}
}

func TestPurchaseAgentAndSchedulerAdapters(t *testing.T) {
	app, identity := purchaseAdapterApplications(t)
	ctx := requestcontext.WithTenantID(t.Context(), "tenant-primary")
	actor := func(role string) principalmodel.Principal {
		r, err := identity.Principals().Resolve(ctx, identitysdk.PrincipalResolutionRequest{SubjectID: identitysdk.SubjectID(role + "-user"), RoleKey: role})
		if err != nil {
			t.Fatal(err)
		}
		return principalmodel.NewPrincipalFromIdentity(r.Principal, "test-"+role)
	}
	buyer, manager := actor("buyer"), actor("manager")
	agent := transport.NewAgentActionAdapterForTest(app.Actions)
	schedule := func(definition, operation, key string, body map[string]any) error {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		_, err = app.TargetExecutions.Execute(ctx, dispatch.ExecutionRequest{
			ExecutionID: key, DefinitionKey: definition, IdempotencyKey: key,
			Target: dispatch.Target{Owner: "business_action", ObjectKey: "purchase", Operation: operation, RunAsRole: "purchase_job", Payload: raw},
		})
		return err
	}
	input := map[string]any{"supplier": "S", "lines": []any{map[string]any{"sku": "A", "quantity": 1, "unit_cents": 500001}}, "status": "approved"}
	_, err := agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{ActionKey: "purchase.open_draft", ObjectKey: "purchase", Principal: buyer, Input: input, IdempotencyKey: "bad-agent"})
	if apperror.CodeOf(err) != "backend.validation.unknown_field" {
		t.Fatalf("agent accepted a supplied status or failed too early: %v", err)
	}
	if err := schedule("draft", "purchase.open_draft", "bad-schedule", input); apperror.CodeOf(err) != "backend.validation.unknown_field" {
		t.Fatalf("scheduler accepted a supplied status or failed too early: %v", err)
	}
	delete(input, "status")
	created, err := agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{ActionKey: "purchase.open_draft", ObjectKey: "purchase", Principal: buyer, Input: input, IdempotencyKey: "agent-draft"})
	obj, _ := created.Object.(*actionmodel.ActionObjectResult)
	if err != nil || obj == nil || len(obj.CreatedRecords) != 2 {
		t.Fatalf("agent draft: %s %v %+v", apperror.CodeOf(err), err, created)
	}
	id, _ := obj.Output["id"].(string)
	if id == "" {
		t.Fatal("missing purchase ID")
	}
	if err := schedule("draft", "purchase.open_draft", "scheduled-draft", input); err != nil {
		t.Fatalf("scheduler draft: %s %v %v", apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	_, err = agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{ActionKey: "purchase.approve", ObjectKey: "purchase", RecordID: id, Principal: manager, Input: map[string]any{"revision": 1}, IdempotencyKey: "approve-draft"})
	if apperror.CodeOf(err) != "purchase.wrong_approver" {
		t.Fatalf("draft approval through agent: %s %v", apperror.CodeOf(err), err)
	}
	if err := schedule("approve", "purchase.approve", "approve-in-payload", map[string]any{"record_id": id, "revision": 1}); apperror.CodeOf(err) != "backend.action.object_action_required" {
		t.Fatalf("scheduler must reject record actions even with an explicit target in the payload: %v", err)
	}
	page, err := app.Records.ListRecords(ctx, "purchase", recordmodel.RecordListQuery{}, buyer)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("header count=%d err=%v", len(page.Items), err)
	}
	applicants := map[string]bool{}
	for _, row := range page.Items {
		if row.Data["status"] != "draft" {
			t.Fatalf("bypassed approval: %v", row.Data)
		}
		key, _ := row.Data["applicant"].(string)
		applicants[key] = true
	}
	if !applicants[buyer.UserID] || !applicants[string(identitysdk.WorkflowWorkloadSubjectID("scheduler:draft"))] {
		t.Fatalf("incorrect actors: %v", applicants)
	}
}
