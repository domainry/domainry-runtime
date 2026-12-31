package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/application/notificationfacade"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	automationstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/automation"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type approvePurchase struct{ calls atomic.Int32 }

func (*approvePurchase) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "purchase.approve", ObjectKey: "purchase", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/approval.Request", OutputType: "example.com/approval.Receipt",
		ObjectCapabilities:     []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
		NotificationEventTypes: []string{approvalEvent},
	}
}
func (h *approvePurchase) Invoke(ctx context.Context, execution runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	h.calls.Add(1)
	id := execution.Identity().RecordID
	result, err := execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: "purchase", RecordID: id, Fields: map[string]any{"phase": "approved"}})
	if err != nil {
		return nil, err
	}
	amount := fmt.Sprint(result.Record.Fields["amount"])
	at, err := time.Parse(time.RFC3339Nano, result.Record.UpdatedAt)
	if err != nil {
		return nil, err
	}
	receipt, err := runtimeext.StageNotification(ctx, execution, runtimeext.NotificationIntent{
		EventType: approvalEvent, SourceEventID: id + ":approved", DedupeKey: id + ":approved", RecipientUserIDs: []string{approvalRecipient},
		SubjectObjectKey: "purchase", SubjectRecordID: id, SubjectVersion: result.Record.UpdatedAt, OccurredAt: at,
		Variables: []runtimeext.NotificationVariable{{Key: "amount", StringValue: &amount}},
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"notification": receipt.ID})
}

type approvalProject struct {
	approvalReceiver
	app     composition.RuntimeApplications
	actor   principalmodel.Principal
	id      string
	handler *approvePurchase
}

func approvalRule(key, to, field, value string) automationmodel.AutomationRuleSchema {
	return automationmodel.AutomationRuleSchema{
		Key: key, Name: key, ObjectKey: "purchase", Enabled: true,
		Trigger:      automationmodel.AutomationTriggerSchema{Phase: "before", Operation: "transition", FromState: "draft", ToState: to},
		Instructions: []automationmodel.AutomationInstructionSchema{{Key: "derive", Type: "derive_fields", Config: map[string]any{"fields": map[string]any{field: value}}}},
	}
}

func openApprovalProject(t *testing.T, saas bool, rules ...automationmodel.AutomationRuleSchema) approvalProject {
	t.Helper()
	r := openApprovalReceiver(t)
	var compiler runtimeNotificationCompiler
	if saas {
		scope := notificationTenantScope{tenantID: approvalTenant, applicationKey: "runtime"}
		if err := r.store.BindNotificationSaaSPublications(scope.publicationScope()); err != nil {
			t.Fatal(err)
		}
		compiler = notificationfacade.SaaSCompiler{ApplicationKey: scope.applicationKey}
	} else {
		embedded, err := notificationfacade.NewModuleCompiler(r.module)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.store.BindNotificationTransactions(embedded.Transactions()); err != nil {
			t.Fatal(err)
		}
		compiler = embedded
	}
	callbacks := runtimeStartupCallbacks{notificationManagement: compiler, workflowNotificationScope: principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "purchase approval notification")}
	model, err := projectmodel.Decode([]byte(`{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"amount":"currency!","status":"select![open|closed]=open","phase":"select![draft|approved|returned]=draft","note":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	h := &approvePurchase{}
	ext := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{h}, Definitions: runtimeext.ProjectDefinitions{
		NotificationEventTypes: []contract.NotificationEventType{purchaseApprovalEvent()}, AutomationRules: rules,
		RecordPolicies: []runtimeext.RecordPolicySet{{ObjectKey: "purchase", StateMachine: &runtimeext.StateMachine{Key: "purchase_flow", Field: "phase", Initial: "draft", Transitions: []runtimeext.Transition{
			{From: "draft", To: "approved", ActionKey: "purchase.approve", UnchangedFields: []string{"amount"}},
		}}}},
	}}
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
	app := testkit.NewRuntimeServices(t.Context(), testkit.RuntimeServicesConfig{Store: r.store, ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName,
		Objects: compiled.Objects, ProjectExtensions: registry, IdentityProjection: approvalDirectory{}, RecordNotificationCompiler: callbacks.CompileNotification,
	}).Applications()
	if errs := app.Actions.CatalogValidationErrors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	perms := []string{"purchase.create", "purchase.update", "purchase.read", "purchase.approve"}
	bundle := accessfixture.Bundle{Key: "approver", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
	for _, field := range compiled.Objects[0].Fields {
		bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "purchase", FieldKey: field.Key, Read: true, Write: true})
	}
	actor := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: approvalTenant, UserID: "manager", RoleKey: bundle.Key, OrgID: "sales"}}, bundle)
	order, err := app.Records.CreateRecord(t.Context(), "purchase", map[string]any{"amount": "42.00", "note": "original"}, actor)
	if err != nil {
		t.Fatal(err)
	}
	return approvalProject{approvalReceiver: r, app: app, actor: actor, id: order.RecordID, handler: h}
}

func (p approvalProject) approve(t *testing.T) (actionmodel.ActionInvocationResult, error) {
	return p.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "purchase", ActionKey: "purchase.approve", RecordID: p.id, Principal: p.actor, IdempotencyKey: "order-approval"})
}
func (p approvalProject) checkOrder(t *testing.T, status, note string) {
	t.Helper()
	row, err := p.app.Records.GetRecord(t.Context(), "purchase", p.id, p.actor)
	if err != nil || row.Data["amount"] != "42.00" || row.Data["phase"] != status || row.Data["status"] != "open" || row.Data["note"] != note {
		t.Fatalf("order %+v err=%v", row, err)
	}
}
func (p approvalProject) checkOneRun(t *testing.T) {
	t.Helper()
	runs, err := automationstore.NewAutomationExecutionStore(p.store).ListExecutions(t.Context(), approvalTenant, automationmodel.AutomationExecutionFilter{ObjectKey: "purchase", RecordID: p.id, Phase: "before"})
	if err != nil || len(runs) != 1 || runs[0].RuleKey != "stamp" || runs[0].Status != "succeeded" || p.handler.calls.Load() != 1 {
		t.Fatalf("before automation: %+v handler calls=%d err=%v", runs, p.handler.calls.Load(), err)
	}
}

func approvalReceipt(t *testing.T, result actionmodel.ActionInvocationResult) string {
	t.Helper()
	data, _ := result.Output["data"].(map[string]any)
	id, _ := data["notification"].(string)
	if id == "" {
		t.Fatalf("missing notification receipt for invocation %s: %v", result.InvocationID, result.Output["data"])
	}
	return id
}

func TestApprovalNotificationFinalValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		rule   automationmodel.AutomationRuleSchema
		reject string
	}{
		{"approved", approvalRule("stamp", "approved", "note", "checked"), ""},
		{"tampered", approvalRule("stamp", "approved", "amount", "99.00"), "backend.transition.field_changed"},
		{"cancelled", approvalRule("stamp", "approved", "phase", "draft"), "backend.transition.invalid_transition"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openApprovalProject(t, false, tc.rule, approvalRule("on_return", "returned", "amount", "9.00"))
			first, err := p.approve(t)
			if tc.reject != "" {
				if apperror.CodeOf(err) != tc.reject {
					t.Fatalf("expected field protection: %v %v", apperror.CodeOf(err), err)
				}
				if _, err := p.approve(t); err == nil {
					t.Fatal("policy rejection replayed as success")
				}
				p.checkOrder(t, "draft", "original")
				if n, err := p.workers.ProcessDueInboxEvents(t.Context(), 10); err != nil || n != 0 || len(p.inbox(t)) != 0 {
					t.Fatalf("rejected approval notified %d: %v", n, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("approve %v: %v", apperror.CodeOf(err), err)
			}
			replay, err := p.approve(t)
			if err != nil || first.InvocationID == "" || replay.InvocationID != first.InvocationID {
				t.Fatalf("replay %+v %v", replay, err)
			}
			p.checkOrder(t, "approved", "checked")
			p.checkOneRun(t)
			if n, err := p.workers.ProcessDueInboxEvents(t.Context(), 10); err != nil || n != 1 {
				t.Fatalf("processed %d: %v", n, err)
			}
			id := approvalReceipt(t, first)
			if approvalReceipt(t, replay) != id {
				t.Fatal("notification receipt changed on replay")
			}
			if items := p.inbox(t); len(items) != 1 || items[0].EventID != id || items[0].Body != "Approved 42.00." {
				t.Fatalf("items: %+v receipt: %+v", items, first.Output)
			}
		})
	}
}

func TestApprovalNotificationCollisionRollsBackOrder(t *testing.T) {
	p := openApprovalProject(t, false, approvalRule("stamp", "approved", "note", "checked"))
	// A previous producer has already used the same source identity for a
	// different payload. The transactional event insert must abort the approval.
	intent := contract.NotificationIntent{
		TenantID: approvalTenant, SourceEventID: p.id + ":approved", EventType: approvalEvent, SubjectType: "purchase",
		SubjectID: p.id, SubjectVersion: "1", DedupeKey: p.id + ":approved", OccurredAt: p.clock.Now().Format(time.RFC3339Nano),
		RecipientUserIDs: []string{approvalRecipient}, Variables: map[string]any{"amount": "8.00"},
	}
	existing, created, err := p.module.Publisher().PublishIntent(t.Context(), intent)
	if err != nil || !created {
		t.Fatalf("seed notification: %v", err)
	}
	if _, err := p.approve(t); apperror.CodeOf(err) != "backend.mutation.unique_conflict" {
		t.Fatalf("expected transactional collision, got %v", err)
	}
	if _, err := p.approve(t); err == nil {
		t.Fatal("a rolled back approval replayed as successful")
	}
	p.checkOrder(t, "draft", "original")
	if n, err := p.workers.ProcessDueInboxEvents(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("inbox processed %d: %v", n, err)
	}
	if items := p.inbox(t); len(items) != 1 || items[0].EventID != existing.EventID || items[0].Body != "Approved 8.00." {
		t.Fatalf("unexpected mailbox after rollback: %+v", items)
	}
}
