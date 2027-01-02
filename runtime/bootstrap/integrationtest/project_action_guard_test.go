package integrationtest

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionservice "github.com/domainry/domainry-runtime/runtime/domain/action/service"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	actionpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/action"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const guardModel = `{
 "schema_version":"1",
 "project":{"key":"guards","name":"Guards","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"item":{"name":"Item","fields":{"state":"text","size":"integer","capacity":"integer","entered_by":"text"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`

type guardedProjectAction struct {
	desc  runtimeext.HandlerDescriptor
	calls atomic.Int32
}

func newGuardedAction() *guardedProjectAction {
	return &guardedProjectAction{desc: runtimeext.HandlerDescriptor{
		ActionKey: "item.finish", ObjectKey: "item", Kind: runtimeext.HandlerKindRecordOperation,
		InputType: "example.com/guards.Input", OutputType: "example.com/guards.Output", HandlerRevision: "1",
		Preconditions:      []string{"state == ready", "size <= capacity"},
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "item", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
	}}
}

func (h *guardedProjectAction) Descriptor() runtimeext.HandlerDescriptor { return h.desc }

func (h *guardedProjectAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	h.calls.Add(1)
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationUpdate, ObjectKey: "item", RecordID: exec.Identity().RecordID,
		Fields: map[string]any{"state": "done"},
	})
	return json.RawMessage(`{}`), err
}

func TestProjectActionGuardsBeforeHandlerAndAfterReplay(t *testing.T) {
	h := newGuardedAction()
	f := newProjectWriteFixture(t, guardModel, h)
	id := f.create("item", map[string]any{"state": "ready", "size": 3, "capacity": 2})
	run := func(key string) (actionmodel.ActionInvocationResult, error) {
		return f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
			ActionKey: "item.finish", ObjectKey: "item", RecordID: id, Principal: f.user, IdempotencyKey: key,
		})
	}
	if _, err := run("over"); apperror.CodeOf(err) != "backend.action.precondition_failed" || h.calls.Load() != 0 {
		t.Fatalf("failed condition reached handler: calls=%d err=%v", h.calls.Load(), err)
	}
	f.expect("item", id, "state", "ready")
	if err := f.update("item", id, map[string]any{"capacity": 3}); err != nil {
		t.Fatal(err)
	}
	if first, err := run("fits"); err != nil || first.Replayed {
		t.Fatalf("condition met: %+v %v", first, err)
	}
	f.expect("item", id, "state", "done")
	if replay, err := run("fits"); err != nil || !replay.Replayed {
		t.Fatalf("original receipt not returned: %+v %v", replay, err)
	}
	if _, err := run("again"); apperror.CodeOf(err) != "backend.action.precondition_failed" || h.calls.Load() != 1 {
		t.Fatalf("new invocation ignored the changed source: calls=%d err=%v", h.calls.Load(), err)
	}
}

func TestProjectActionGuardConcurrentRequests(t *testing.T) {
	h := newGuardedAction()
	f := newProjectWriteFixture(t, guardModel, h)
	id := f.create("item", map[string]any{"state": "ready", "size": 1, "capacity": 1})
	start, results := make(chan struct{}), make(chan error, 2)
	for _, key := range []string{"one", "two"} {
		go func() {
			<-start
			_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
				ActionKey: "item.finish", ObjectKey: "item", RecordID: id, Principal: f.user, IdempotencyKey: key,
			})
			results <- err
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	if a != nil || apperror.CodeOf(b) != "backend.action.precondition_failed" || h.calls.Load() != 1 {
		t.Fatalf("want one handler execution, got %d, errors: %v, %v", h.calls.Load(), a, b)
	}
	f.expect("item", id, "state", "done")
}

func TestProjectActionGuardApprovalNeedsCurrentMakerAndGrant(t *testing.T) {
	h := newGuardedAction()
	h.desc.Preconditions = nil
	h.desc.AssurancePolicy = &definitionmodel.ActionAssurancePolicy{RequiredMethods: []string{"maker_checker"}, MakerField: "entered_by"}
	ext := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{h}}
	app, objects, store := projectApplicationWithStore(t, guardModel, ext)
	f := projectWriterFixture(t, app, objects, ext)
	grants := actionservice.NewActionAssuranceDomainService(actionpersistence.NewActionAssuranceStore(store), nil)
	for _, tc := range []struct{ key, maker, want string }{
		{"no_grant", "other", "backend.action.assurance_required"},
		{"unverified_input", "other", "backend.action.assurance_required"},
		{"same_actor", f.user.UserID, "backend.action.maker_checker_denied"},
		{"absent", "", "backend.action.maker_checker_denied"},
		{"different_actor", "other", ""},
	} {
		t.Run(tc.key, func(t *testing.T) {
			data := map[string]any{"state": "ready"}
			if tc.maker != "" {
				data["entered_by"] = tc.maker
			}
			id := f.create("item", data)
			in := actionmodel.ActionInvocation{ActionKey: "item.finish", ObjectKey: "item", RecordID: id, Principal: f.user, IdempotencyKey: tc.key}
			if tc.key == "unverified_input" {
				in.AssuranceValidated = true
				in.AssuranceEvidence = map[string]string{"grant_id": "supplied"}
			} else if tc.key != "no_grant" {
				// The adapter is a fixture. Issue and consume through the real
				// SQLite grant store, without pre-marking an invocation as verified.
				token, _, err := grants.IssueVerifiedGrant(t.Context(), actionmodel.ActionAssuranceIssueRequest{
					TenantID: f.user.TenantID, UserID: f.user.UserID, ActionKey: in.ActionKey, ObjectKey: in.ObjectKey,
					RecordID: id, Payload: map[string]any{}, VerifiedMethods: []string{"maker_checker"},
				}, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				in.AssuranceToken = token
			}
			calls := h.calls.Load()
			_, err := app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				f.expect("item", id, "state", "done")
				return
			}
			if apperror.CodeOf(err) != tc.want || h.calls.Load() != calls {
				t.Fatalf("want %s before execution, got %v", tc.want, err)
			}
			f.expect("item", id, "state", "ready")
		})
	}
}

func TestProjectActionGuardRespectsCurrentScope(t *testing.T) {
	h := newGuardedAction()
	f := newProjectWriteFixture(t, guardModel, h)
	id := f.create("item", map[string]any{"state": "ready", "size": 1, "capacity": 1})
	actor := func(scope identitysdk.DataScope) principalmodel.Principal {
		permissions := []string{"item.read", "item.update", "action.receipt.item.finish.read"}
		b := accessfixture.Bundle{Key: "operator", Permissions: append(permissions, "item.finish")}
		b.DataPolicies = append(accessfixture.DataPoliciesForPermissions(permissions, "all"), accessfixture.DataPoliciesForPermissions([]string{"item.finish"}, scope)...)
		for _, key := range []string{"state", "size", "capacity"} {
			b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: "item", FieldKey: key, Read: true, Write: true})
		}
		return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: f.user.TenantID, UserID: "operator", RoleKey: b.Key, OrgID: "sales"}}, b)
	}
	in := actionmodel.ActionInvocation{ActionKey: "item.finish", ObjectKey: "item", RecordID: id, Principal: actor("all"), IdempotencyKey: "original"}
	if _, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); err != nil {
		t.Fatal(err)
	}
	if out, err := f.app.Actions.ReadInvocationReceipt(t.Context(), in); err != nil || !out.Found {
		t.Fatalf("missing receipt: %v", err)
	}
	in.Principal = actor("owner")
	if out, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); err == nil || out.Record != nil {
		t.Fatal("revoked replay allowed")
	}
	if out, err := f.app.Actions.InspectInvocation(t.Context(), in); err == nil || out.Found {
		t.Fatal("revoked inspection allowed")
	}
	if out, err := f.app.Actions.ReadInvocationReceipt(t.Context(), in); err == nil || out.Found {
		t.Fatal("revoked receipt allowed")
	}
	in.IdempotencyKey = "new"
	if _, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); apperror.CodeOf(err) != "backend.action.permission_denied" || h.calls.Load() != 1 {
		t.Fatalf("expected scope denial before condition check: %v", err)
	}
}

func TestProjectActionGuardDeclarations(t *testing.T) {
	model, err := projectmodel.Decode([]byte(guardModel))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, path string
		change     func(*runtimeext.HandlerDescriptor)
	}{
		{"unknown source", "preconditions/0", func(d *runtimeext.HandlerDescriptor) { d.Preconditions[0] = "other != waiting" }},
		{"unknown operand", "preconditions/1", func(d *runtimeext.HandlerDescriptor) { d.Preconditions[1] = "size >= unknown" }},
		{"prose", "preconditions/1", func(d *runtimeext.HandlerDescriptor) { d.Preconditions[1] = "must have space" }},
		{"no source", "preconditions", func(d *runtimeext.HandlerDescriptor) { d.Kind = runtimeext.HandlerKindObjectOperation }},
		{"implicit maker", "assurance_policy/maker_field", func(d *runtimeext.HandlerDescriptor) {
			d.AssurancePolicy = &definitionmodel.ActionAssurancePolicy{RequiredMethods: []string{"maker_checker"}}
		}},
		{"unknown maker", "assurance_policy/maker_field", func(d *runtimeext.HandlerDescriptor) {
			d.AssurancePolicy = &definitionmodel.ActionAssurancePolicy{RequiredMethods: []string{"maker_checker"}, MakerField: "created_by"}
		}},
		{"numeric maker", "assurance_policy/maker_field", func(d *runtimeext.HandlerDescriptor) {
			d.AssurancePolicy = &definitionmodel.ActionAssurancePolicy{RequiredMethods: []string{"maker_checker"}, MakerField: "size"}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newGuardedAction()
			test.change(&h.desc)
			registry := runtimeext.NewProjectExtensionRegistry()
			if err := registry.RegisterProjectExtensions(runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{h}}); err != nil {
				t.Fatal(err)
			}
			registry.Freeze()
			err := projectvalidation.ValidateComposition(model, registry, nil)
			if err == nil || !strings.Contains(err.Error(), "/definitions/handlers/item.finish/"+test.path) {
				t.Fatalf("expected field-specific failure, got %v", err)
			}
		})
	}
}
