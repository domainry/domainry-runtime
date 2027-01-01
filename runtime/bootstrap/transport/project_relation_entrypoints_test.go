package transport_test

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	schema "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

const buyingProject = `{
 "schema_version":"1",
 "project":{"key":"buying","name":"Buying","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "supplier":{"name":"Supplier","fields":{"status":"select![approved|disabled]=approved","ceiling":"currency!"},
    "field_policies":{"ceiling":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}},
  "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier","amount":"currency!","status":"select![open|closed]=open"},
    "field_policies":{"amount":{"numeric":{"precision":23,"scale":3,"currency_code":"CNY"}}},
    "constraints":{
     "approved_supplier":{"related_state":{"relation_field":"supplier","target_field":"status","allowed_values":["approved"],"status_field":"status","included_statuses":["open"]}},
     "per_purchase":{"related_limit":{"relation_field":"supplier","value_field":"amount","limit_field":"ceiling","status_field":"status","included_statuses":["open"]}}
    }}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Recurring orders","audience":"service","assignment_mode":"system_managed",
   "permissions":["purchase.read;all","purchase.place;all","supplier.read;all"]}}}`

type orderInput struct {
	Supplier string `json:"supplier"`
	Amount   string `json:"amount"`
}

type termsInput struct {
	Status  string `json:"status"`
	Ceiling string `json:"ceiling"`
}

func buyingProjects(t *testing.T) (orders, terms transactionProject) {
	t.Helper()
	return buyingProjectsForModel(t, buyingProject)
}

func buyingProjectsForModel(t *testing.T, model string, grants ...string) (orders, terms transactionProject) {
	t.Helper()
	place := transactionMutationAction(t, runtimeext.HandlerDescriptor{
		ObjectKey: "purchase", ActionKey: "purchase.place", Kind: runtimeext.HandlerKindObjectOperation,
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityCreate}}},
	}, func(_ runtimeext.ExecutionIdentity, in orderInput) runtimeext.RecordMutation {
		return runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: "purchase",
			Fields: map[string]any{"supplier": in.Supplier, "amount": in.Amount}}
	})
	revise := transactionMutationAction(t, runtimeext.HandlerDescriptor{
		ObjectKey: "supplier", ActionKey: "supplier.revise", Kind: runtimeext.HandlerKindRecordOperation,
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "supplier", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
	}, func(id runtimeext.ExecutionIdentity, in termsInput) runtimeext.RecordMutation {
		return runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: "supplier", RecordID: id.RecordID,
			Fields: map[string]any{"status": in.Status, "ceiling": in.Ceiling}}
	})
	ext := runtimeext.ProjectExtensions{
		BusinessHandlers: []runtimeext.BusinessHandler{place, revise},
		Definitions: runtimeext.ProjectDefinitions{
			Workflows: []schema.WorkflowSchema{
				transactionWorkflow("order", "purchase", "place", false, "supplier", "amount"),
				transactionWorkflow("terms", "supplier", "revise", true, "status", "ceiling"),
			},
			Schedules: []schedulersdk.Definition{{
				Key: "place", Revision: "1", Schedule: schedulersdk.Schedule{Type: "interval", IntervalSeconds: 300},
				Target: schedulersdk.TargetRef{Type: "runtime_operation", Owner: "business_action", Operation: "purchase.place", ObjectKey: "purchase", RunAsRole: "batch_job"},
			}},
		},
	}
	fields := []identitysdk.FieldPolicy{{Resource: "supplier", Field: "*", Read: true, Write: true}, {Resource: "purchase", Field: "*", Read: true, Write: true}}
	buyerGrants := append([]string{"purchase.read", "purchase.place", "purchase.update", "supplier.read", "workflow.order.run"}, grants...)
	app, identity := adapterApplications(t, model, ext, []testkit.IdentityFixtureRole{
		{Key: "buyer", FieldPolicies: fields, Permissions: buyerGrants},
		{Key: "manager", FieldPolicies: fields[:1], Permissions: []string{"supplier.read", "supplier.create", "supplier.revise", "workflow.terms.run"}},
		{Key: "batch_job", Audience: "service", AssignmentMode: "system_managed", FieldPolicies: fields, Permissions: []string{"purchase.read", "purchase.place", "supplier.read"}},
	}, ext.Definitions.Schedules)
	buyer, manager := transactionActor(t, identity, "buyer"), transactionActor(t, identity, "manager")
	return transactionProject{app: app, object: "purchase", operator: buyer},
		transactionProject{app: app, object: "supplier", creator: manager, operator: manager}
}

func TestRelationGuardFailedReceipt(t *testing.T) {
	ctx := transactionContext(t)
	orders, terms := buyingProjects(t)
	id := terms.create(t, map[string]any{"ceiling": "10.00"})
	order, err := orders.invoke(t, orders.operator, "http", "place", "", "order", map[string]any{"supplier": id, "amount": "10.000"})
	orderID, _ := order["id"].(string)
	if err != nil || orderID == "" {
		t.Fatalf("missing order: %+v %v", order, err)
	}
	in := actionmodel.ActionInvocation{
		ObjectKey: "supplier", RecordID: id, ActionKey: "supplier.revise", Principal: terms.operator,
		Input: map[string]any{"status": "approved", "ceiling": "9.99"}, IdempotencyKey: "lower",
	}
	deny := func() {
		t.Helper()
		got, err := terms.app.Actions.Invoke(ctx, actionmodel.ActionSourceAgent, in)
		if apperror.CodeOf(err) != recordmodel.RelatedConflictCode || got.ErrorCode != recordmodel.RelatedConflictCode ||
			got.Status != "failed" || got.Retryable || got.InvocationID != in.IdempotencyKey || got.Source != actionmodel.ActionSourceAgent ||
			got.Record != nil || got.Object != nil || got.Output != nil || got.RecordVersions != nil || got.OutboxIDs != nil {
			t.Fatalf("unexpected failure receipt: %+v %v", got, err)
		}
		if row := terms.read(t, id); row.Data["ceiling"] != "10.00" {
			t.Fatalf("uncommitted terms: %+v", row)
		}
	}
	deny()
	// Closing the order makes a fresh request valid. Replaying the old
	// failure must not turn it into a newly authorized write.
	if _, err := orders.app.Records.UpdateRecord(ctx, "purchase", orderID, map[string]any{"status": "closed"}, orders.operator); err != nil {
		t.Fatal(err)
	}
	deny()
	in.IdempotencyKey = "after-close"
	got, err := terms.app.Actions.Invoke(ctx, actionmodel.ActionSourceAgent, in)
	if err != nil || got.Record == nil || got.Record.RecordID != id || terms.read(t, id).Data["ceiling"] != "9.99" {
		t.Fatalf("fresh request did not commit: %+v %v", got, err)
	}
}

func TestRelationGuardEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			ctx := transactionContext(t)
			orders, terms := buyingProjects(t)
			id := terms.create(t, map[string]any{"ceiling": "10.00"})
			disabled := terms.create(t, map[string]any{"ceiling": "10.00", "status": "disabled"})
			const conflict = recordmodel.RelatedConflictCode
			place := func(key, supplier, amount, want string) string {
				t.Helper()
				in := map[string]any{"supplier": supplier, "amount": amount}
				if entry == "workflow" {
					return orders.workflow(t, orders.operator, "order", key, in, want)
				}
				var receipt string
				var err error
				if entry == "scheduler" {
					r, failure := orders.schedule(t, "place", key, in)
					receipt, err = r.ID, failure
				} else {
					out, failure := orders.invoke(t, orders.operator, entry, "place", "", key, in)
					receipt, _ = out["id"].(string)
					err = failure
				}
				if (err == nil && want != "") || (err != nil && apperror.CodeOf(err) != want) || (receipt != "") != (want == "") {
					t.Fatalf("%s: expected %q, got %s %v receipt %q", key, want, apperror.CodeOf(err), err, receipt)
				}
				return receipt
			}
			verify := func(count int) []recordmodel.Record {
				t.Helper()
				page, err := orders.app.Records.ListRecords(ctx, "purchase", recordmodel.RecordListQuery{}, orders.operator)
				if err != nil || len(page.Items) != count {
					t.Fatalf("expected %d orders, got %v %v", count, page.Items, err)
				}
				return page.Items
			}
			place("disabled", disabled, "1.000", conflict)
			place("over", id, "10.001", conflict)
			place("missing", "missing-supplier", "1.000", recordmodel.RelatedUnavailableCode)
			verify(0)
			if place("exact", id, "10.000", "") != place("exact", id, "10.000", "") {
				t.Fatal("duplicate order receipt")
			}
			row := verify(1)[0]
			if row.Data["supplier"] != id || row.Data["amount"] != "10.000" || row.Data["status"] != "open" {
				t.Fatalf("unexpected order: %+v", row)
			}
			if entry == "scheduler" {
				// Supplier terms are record operations and are never scheduled.
				return
			}
			if _, err := orders.app.Records.GetRecord(ctx, "purchase", row.RecordID, terms.operator); err == nil {
				t.Fatal("supplier manager could read the order")
			}
			revise := func(key, status, ceiling, want string) {
				t.Helper()
				in := map[string]any{"status": status, "ceiling": ceiling}
				if entry == "workflow" {
					in["target"] = id
					terms.workflow(t, terms.operator, "terms", key, in, want)
					return
				}
				out, err := terms.invoke(t, terms.operator, entry, "revise", id, key, in)
				if (err == nil && (want != "" || out["id"] != id)) || (err != nil && apperror.CodeOf(err) != want) {
					t.Fatalf("%s: expected %q, got %s %v %v", key, want, apperror.CodeOf(err), err, out)
				}
				if err != nil && strings.Contains(err.Error(), row.RecordID) {
					t.Fatal("conflict disclosed the hidden order")
				}
			}
			revise("lower", "approved", "9.99", conflict)
			revise("disable", "disabled", "10.00", conflict)
			if got := terms.read(t, id); got.Data["status"] != "approved" || got.Data["ceiling"] != "10.00" {
				t.Fatalf("blocked terms changed: %+v", got)
			}
			if _, err := orders.app.Records.UpdateRecord(ctx, "purchase", row.RecordID, map[string]any{"status": "closed"}, orders.operator); err != nil {
				t.Fatal(err)
			}
			revise("closed", "disabled", "9.99", "")
			if got := terms.read(t, id); got.Data["status"] != "disabled" || got.Data["ceiling"] != "9.99" {
				t.Fatalf("closed order still blocks supplier: %+v", got)
			}
			place("after", id, "1.000", conflict)
			verify(1)
		})
	}
}
