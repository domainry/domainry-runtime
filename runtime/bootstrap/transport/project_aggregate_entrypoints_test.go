package transport_test

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/transport"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const budgetProject = `{
 "schema_version":"1",
 "project":{"key":"buying","name":"Buying","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "supplier":{"name":"Supplier","fields":{"status":"select![approved|disabled]=approved","ceiling":"currency!;min=0","slots":"integer!=2;min=0"},
    "field_policies":{"ceiling":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}},
  "purchase":{"name":"Purchase","fields":{"supplier":"relation!->supplier","amount":"currency!;min=0","status":"select![open|closed|deleted]=open","deleted_at":"datetime","deleted_by":"text"},
    "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"open"},
    "field_policies":{"amount":{"numeric":{"precision":23,"scale":3,"currency_code":"CNY"}}},
    "constraints":{
     "open_total":{"related_aggregate":{"relation_field":"supplier","aggregate":"sum","value_field":"amount","limit_field":"ceiling","status_field":"status","included_statuses":["open"]}},
     "open_count":{"related_aggregate":{"relation_field":"supplier","aggregate":"count","limit_field":"slots","status_field":"status","included_statuses":["open"]}}
    }}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]},
 "batch_job":{"name":"Recurring orders","audience":"service","assignment_mode":"system_managed",
   "permissions":["purchase.read;all","purchase.place;all","supplier.read;all"]}}}`

type purchaseBudget struct {
	orders, terms transactionProject
	supplier      string
}

func newPurchaseBudget(t *testing.T) purchaseBudget {
	t.Helper()
	orders, terms := buyingProjectsForModel(t, budgetProject, "purchase.delete")
	return purchaseBudget{orders: orders, terms: terms, supplier: terms.create(t, map[string]any{"ceiling": "100.00"})}
}

func requireBudgetConflict(t *testing.T, err error, rule string) {
	t.Helper()
	params := apperror.ParamsOf(err)
	if apperror.KindOf(err) != apperror.KindConflict || apperror.CodeOf(err) != recordmodel.AggregateConflictCode ||
		params["object"] != "purchase" || params["policy"] != "purchase.related_aggregate."+rule || len(params) != 2 {
		t.Fatalf("expected only the %s rule, got %q %v", rule, apperror.CodeOf(err), params)
	}
}

func (b purchaseBudget) place(t *testing.T, entry, key, amount, rule string) string {
	t.Helper()
	p := b.orders
	in := map[string]any{"supplier": b.supplier, "amount": amount}
	if entry == "workflow" {
		var code string
		if rule != "" {
			code = recordmodel.AggregateConflictCode
		}
		return p.workflow(t, p.operator, "order", key, in, code)
	}
	var id string
	var err error
	if entry == "scheduler" {
		receipt, failure := p.schedule(t, "place", key, in)
		id, err = receipt.ID, failure
	} else {
		out, failure := p.invoke(t, p.operator, entry, "place", "", key, in)
		id, _ = out["id"].(string)
		err = failure
	}
	if rule != "" {
		requireBudgetConflict(t, err, rule)
		if id != "" {
			t.Fatalf("failed order returned %q", id)
		}
	} else if err != nil || id == "" {
		t.Fatalf("missing order receipt for %s: %v", key, err)
	}
	return id
}

// Check the committed rows independently of action and workflow receipts.
func (b purchaseBudget) check(t *testing.T, deletedID string, amounts ...string) map[string]string {
	t.Helper()
	p := b.orders
	page, err := p.app.Records.ListRecords(transactionContext(t), "purchase", recordmodel.RecordListQuery{}, p.operator)
	count := len(amounts)
	if deletedID != "" {
		count++
	}
	if err != nil || len(page.Items) != count {
		t.Fatalf("expected %v, got %v %v", amounts, page.Items, err)
	}
	ids := make(map[string]string)
	for _, r := range page.Items {
		if r.RecordID == deletedID {
			if !r.Deleted || r.Data["status"] != "deleted" {
				t.Fatalf("missing soft deletion: %+v", r)
			}
			continue
		}
		if r.Deleted || r.Data["supplier"] != b.supplier || r.Data["status"] != "open" {
			t.Fatalf("unexpected purchase: %+v", r)
		}
		ids[r.Data["amount"].(string)] = r.RecordID
	}
	for _, amount := range amounts {
		if ids[amount] == "" {
			t.Fatalf("missing amount %s in %v", amount, ids)
		}
	}
	return ids
}

func TestAggregateEntryPoints(t *testing.T) {
	for _, entry := range []string{"http", "agent", "workflow", "scheduler"} {
		t.Run(entry, func(t *testing.T) {
			ctx := transactionContext(t)
			b := newPurchaseBudget(t)
			p := b.orders
			first := b.place(t, entry, "first", "60.000", "")
			if first != b.place(t, entry, "first", "60.000", "") {
				t.Fatal("replay changed receipt")
			}
			b.place(t, entry, "over", "40.001", "open_total")
			id := b.check(t, "", "60.000")["60.000"]
			b.place(t, entry, "exact", "40.000", "")
			b.place(t, entry, "extra", "0.000", "open_count")
			b.check(t, "", "60.000", "40.000")
			if err := p.app.Records.DeleteRecord(ctx, "purchase", id, p.operator); err != nil {
				t.Fatal(err)
			}
			// Both failures would now fit. Only a new request may consume the slot.
			b.place(t, entry, "over", "40.001", "open_total")
			b.place(t, entry, "extra", "0.000", "open_count")
			b.check(t, id, "40.000")
			b.place(t, entry, "replacement", "40.001", "")
			if _, err := p.app.Records.RestoreRecord(ctx, "purchase", id, p.operator); apperror.CodeOf(err) != recordmodel.AggregateConflictCode {
				t.Fatalf("restore ignored occupied capacity: %v", err)
			}
			replacement := b.check(t, id, "40.000", "40.001")["40.001"]
			if err := p.app.Records.DeleteRecord(ctx, "purchase", replacement, p.operator); err != nil {
				t.Fatal(err)
			}
			if _, err := p.app.Records.RestoreRecord(ctx, "purchase", id, p.operator); err != nil {
				t.Fatal(err)
			}
			if b.check(t, replacement, "60.000", "40.000")["60.000"] != id {
				t.Fatal("restore did not preserve the original order")
			}
		})
	}
}

func TestAggregateHiddenOrdersBlockBudgetCut(t *testing.T) {
	b := newPurchaseBudget(t)
	b.place(t, "http", "one", "60.000", "")
	b.place(t, "agent", "two", "40.000", "")
	id := b.check(t, "", "60.000", "40.000")["40.000"]
	ctx := transactionContext(t)
	p, s := b.orders, b.terms
	if _, err := p.app.Records.GetRecord(ctx, "purchase", id, s.operator); err == nil {
		t.Fatal("supplier manager could read purchases")
	}
	lower := func(key string) error {
		_, err := s.invoke(t, s.operator, "agent", "revise", b.supplier, key, map[string]any{"status": "approved", "ceiling": "99.99"})
		return err
	}
	requireBudgetConflict(t, lower("cut"), "open_total")
	if _, err := p.app.Records.UpdateRecord(ctx, "purchase", id, map[string]any{"status": "closed"}, p.operator); err != nil {
		t.Fatal(err)
	}
	requireBudgetConflict(t, lower("cut"), "open_total")
	if s.read(t, b.supplier).Data["ceiling"] != "100.00" {
		t.Fatal("failed cut changed supplier budget")
	}
	if err := lower("fresh"); err != nil || s.read(t, b.supplier).Data["ceiling"] != "99.99" {
		t.Fatalf("closed order still consumed budget: %v", err)
	}
}

func TestAggregateConcurrentHTTPAndAgent(t *testing.T) {
	b := newPurchaseBudget(t)
	p := b.orders
	ctx := transactionContext(t)
	agent := transport.NewAgentActionAdapterForTest(p.app.Actions)
	start, results := make(chan struct{}), make(chan error, 2)
	go func() {
		<-start
		_, err := postAction(ctx, p.app, p.operator, "purchase/actions/purchase.place", "web", orderInput{Supplier: b.supplier, Amount: "60.000"})
		results <- err
	}()
	go func() {
		<-start
		_, err := agent.InvokeAgentAction(ctx, agentapplication.AgentToolActionInvocation{
			Principal: p.operator, ObjectKey: "purchase", ActionKey: "purchase.place", IdempotencyKey: "agent", RequestID: "agent",
			Input: map[string]any{"supplier": b.supplier, "amount": "60.000"},
		})
		results <- err
	}()
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil {
		t.Fatalf("neither order succeeded: %v %v", first, second)
	}
	requireBudgetConflict(t, second, "open_total")
	b.check(t, "", "60.000")
}
