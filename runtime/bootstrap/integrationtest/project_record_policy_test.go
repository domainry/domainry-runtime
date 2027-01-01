package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

const purchasePolicyProject = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
   "purchase":{"name":"Purchase","fields":{"status":"select![draft|submitted|approved]=draft","supplier":"text","amount":"currency!","note":"text","free":"boolean","units":"integer"}},
   "approval_log":{"name":"Approval","fields":{"purchase_id":"text!"}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`

type purchaseTransition struct {
	key          string
	state        string
	changeAmount bool
}

func (h purchaseTransition) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "purchase." + h.key, ObjectKey: "purchase", Kind: runtimeext.HandlerKindRecordOperation,
		InputType: "example.com/orders.Input", OutputType: "example.com/orders.Output", HandlerRevision: "1",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityUpdate}},
			{ObjectKey: "approval_log", Operations: []string{runtimeext.ObjectCapabilityCreate}},
		},
	}
}

func (h purchaseTransition) Invoke(ctx context.Context, execution runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	id := execution.Identity().RecordID
	if h.state == "approved" {
		// Deliberately stage a second object's write first. Policy failure must
		// leave neither a persisted approval nor a successful Action receipt.
		if _, err := execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
			Operation: runtimeext.MutationCreate, ObjectKey: "approval_log", Fields: map[string]any{"purchase_id": id},
		}); err != nil {
			return nil, err
		}
	}
	fields := map[string]any{"status": h.state}
	if h.changeAmount {
		fields["amount"] = "12.00"
	}
	if _, err := execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationUpdate, ObjectKey: "purchase", RecordID: id, Fields: fields,
	}); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"state": h.state})
}

func purchaseExtensions(changeAmount bool) runtimeext.ProjectExtensions {
	paid := false
	return runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{
			purchaseTransition{key: "submit", state: "submitted"},
			purchaseTransition{key: "approve", state: "approved", changeAmount: changeAmount},
		},
		Definitions: runtimeext.ProjectDefinitions{RecordPolicies: []runtimeext.RecordPolicySet{{
			ObjectKey: "purchase",
			StateMachine: &runtimeext.StateMachine{Key: "purchase_flow", Field: "status", Initial: "draft", Transitions: []runtimeext.Transition{
				{From: "draft", To: "submitted", ActionKey: "purchase.submit", RequiredFields: []string{"supplier"}},
				{From: "submitted", To: "approved", ActionKey: "purchase.approve", UnchangedFields: []string{"amount", "supplier"}},
			}},
			RequireWhen: []runtimeext.RequireWhen{{Key: "paid_quantity", Field: "free", EqualsBool: &paid, RequiredFields: []string{"units"}}},
			FieldLocks:  []runtimeext.FieldLock{{Key: "approved_terms", StateField: "status", States: []string{"approved"}, Fields: []string{"supplier", "amount"}}},
		}}},
	}
}

func TestProjectRecordPoliciesThroughActionAndSQLite(t *testing.T) {
	for _, name := range []string{"approve", "reject_amount_change", "concurrent"} {
		change := name == "reject_amount_change"
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			app, objects := projectApplicationFixture(t, purchasePolicyProject, purchaseExtensions(change))
			actor := func(user string, perms ...string) principalmodel.Principal {
				bundle := accessfixture.Bundle{Key: "purchasing", Permissions: perms, DataPolicies: accessfixture.DataPoliciesForPermissions(perms, "all")}
				for _, object := range objects {
					for _, field := range object.Fields {
						bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: object.Key, FieldKey: field.Key, Read: true, Write: true})
					}
				}
				return accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: user, RoleKey: "purchasing", OrgID: "sales"}}, bundle)
			}
			employee := actor("employee", "purchase.import", "purchase.create", "purchase.update", "purchase.submit", "purchase.read", "approval_log.read")
			manager := actor("manager", "purchase.read", "purchase.update", "purchase.approve", "approval_log.read")
			wantError := func(err error, code string) {
				t.Helper()
				if apperror.CodeOf(err) != code {
					t.Fatalf("want %q, got %v (%q)", code, err, apperror.CodeOf(err))
				}
			}
			create := func(fields map[string]any) (recordmodel.Record, error) {
				fields["amount"] = "10.00"
				return app.Records.CreateRecord(ctx, "purchase", fields, employee)
			}
			_, err := create(map[string]any{"status": "approved"})
			wantError(err, "backend.transition.initial_state_required")
			_, err = create(map[string]any{"free": false})
			wantError(err, "backend.policy.required_when")
			csv := []byte("status,amount,free,units\ndraft,10.00,false,0\napproved,10.00,false,1\ndraft,10.00,false,\n")
			preview, err := app.Records.PreviewImport(ctx, "purchase", csv, employee)
			if err != nil || preview.CanApply || preview.InvalidRows != 2 || len(preview.Rows) != 3 || !preview.Rows[0].Valid {
				t.Fatalf("policy preview: %+v err=%v", preview, err)
			}
			for i, code := range []string{"backend.transition.initial_state_required", "backend.policy.required_when"} {
				issues := preview.Rows[i+1].Issues
				if len(issues) != 1 || issues[0].Code != code {
					t.Fatalf("row %d expected %s, got %+v", i+2, code, issues)
				}
			}
			_, err = app.Records.ApplyImport(ctx, "purchase", csv, employee)
			wantError(err, "backend.import.invalid_rows")
			empty, err := app.Records.ListRecords(ctx, "purchase", recordmodel.RecordListQuery{}, employee)
			if err != nil || len(empty.Items) != 0 {
				t.Fatalf("import left %d rows: %v", len(empty.Items), err)
			}
			valid := []byte("amount,free,units\n10.00,false,0\n")
			if result, err := app.Records.ApplyImport(ctx, "purchase", valid, employee); err != nil || result.Created != 1 {
				t.Fatalf("import without explicit status: %v %v", result, err)
			}
			imported, err := app.Records.ListRecords(ctx, "purchase", recordmodel.RecordListQuery{}, employee)
			if err != nil || len(imported.Items) != 1 || imported.Items[0].Data["status"] != "draft" {
				t.Fatalf("expected the initial status: %v %v", imported.Items, err)
			}
			order, err := create(map[string]any{"free": false, "units": 0, "supplier": "Vendor"})
			if err != nil || order.Data["status"] != "draft" {
				t.Fatalf("draft: %+v, %v", order, err)
			}
			update := func(p principalmodel.Principal, patch map[string]any) error {
				_, err := app.Records.UpdateRecord(ctx, "purchase", order.RecordID, patch, p)
				return err
			}
			wantError(update(employee, map[string]any{"status": nil}), "backend.transition.state_required")
			wantError(update(employee, map[string]any{"status": "submitted"}), "backend.transition.action_required")
			wantError(update(employee, map[string]any{"status": "approved"}), "backend.transition.invalid_transition")
			wantError(update(employee, map[string]any{"units": nil}), "backend.policy.required_when")
			invoke := func(p principalmodel.Principal, key, request string) (actionmodel.ActionInvocationResult, error) {
				return app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
					ObjectKey: "purchase", RecordID: order.RecordID, ActionKey: "purchase." + key, Principal: p, IdempotencyKey: request,
				})
			}
			if _, err := invoke(employee, "submit", "submit-1"); err != nil {
				t.Fatalf("submit: %v", err)
			}
			if _, err := invoke(employee, "approve", "not-allowed"); err == nil {
				t.Fatal("employee approved own order")
			}
			wantError(update(manager, map[string]any{"status": "approved"}), "backend.transition.action_required")
			winner, request := manager, "approve-1"
			var first actionmodel.ActionInvocationResult
			if name == "concurrent" {
				// The second actor may approve but cannot use generic update.
				second := actor("manager2", "purchase.read", "purchase.approve")
				type approval struct {
					actor  principalmodel.Principal
					key    string
					result actionmodel.ActionInvocationResult
					err    error
				}
				out := make(chan approval, 2)
				start := make(chan struct{})
				for _, candidate := range []approval{{actor: manager, key: "approve-1"}, {actor: second, key: "approve-2"}} {
					go func() {
						<-start
						candidate.result, candidate.err = invoke(candidate.actor, "approve", candidate.key)
						out <- candidate
					}()
				}
				close(start)
				a, b := <-out, <-out
				if a.err != nil {
					a, b = b, a
				}
				if a.err != nil || b.err == nil || b.result.Status == "success" {
					t.Fatalf("want one committed approval, got (%s, %v) (%s, %v)", a.result.Status, a.err, b.result.Status, b.err)
				}
				switch apperror.CodeOf(b.err) {
				case "backend.transition.invalid_transition", "backend.record.version_conflict", "backend.mutation.concurrent_change":
				default:
					t.Fatalf("unexpected losing result %q: %v", apperror.CodeOf(b.err), b.err)
				}
				winner, request, first, err = a.actor, a.key, a.result, a.err
			} else {
				first, err = invoke(manager, "approve", request)
			}
			expectedState, logs := "approved", 1
			if change {
				wantError(err, "backend.transition.field_changed")
				expectedState, logs = "submitted", 0
				if replay, err := invoke(winner, "approve", request); err == nil {
					t.Fatalf("failed approval replayed as success: %+v", replay)
				}
			} else {
				if err != nil {
					t.Fatalf("approve: %v", err)
				}
				replay, err := invoke(winner, "approve", request)
				if err != nil || first.InvocationID == "" || first.InvocationID != replay.InvocationID {
					t.Fatalf("replay: %+v %+v, %v", first, replay, err)
				}
				if _, err := invoke(manager, "approve", "approve-again"); err == nil {
					t.Fatal("repeated approval was accepted")
				}
				wantError(update(manager, map[string]any{"amount": "11.00"}), "backend.policy.immutable_after_status")
				if err := update(manager, map[string]any{"note": "OK"}); err != nil {
					t.Fatalf("editable note: %v", err)
				}
			}
			final, err := app.Records.GetRecord(ctx, "purchase", order.RecordID, manager)
			if err != nil || final.Data["status"] != expectedState || final.Data["amount"] != order.Data["amount"] {
				t.Fatalf("order: %#v, %v", final.Data, err)
			}
			page, err := app.Records.ListRecords(ctx, "approval_log", recordmodel.RecordListQuery{}, manager)
			if err != nil || len(page.Items) != logs {
				t.Fatalf("expected %d approvals, got %d, %v", logs, len(page.Items), err)
			}
		})
	}
}
