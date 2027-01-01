package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type purchaseFixture struct {
	projectWriteFixture
	buyer    principalmodel.Principal
	viewer   principalmodel.Principal
	actorFor func(tenant, role, userID string) principalmodel.Principal
}

func purchases(t *testing.T, wrap func(runtimeext.BusinessHandler) runtimeext.BusinessHandler) purchaseFixture {
	t.Helper()
	return openPurchases(t, procurement.Model(), filepath.Join(t.TempDir(), "procurement.db"), wrap)
}

func openPurchases(t *testing.T, source, path string, wrap func(runtimeext.BusinessHandler) runtimeext.BusinessHandler) purchaseFixture {
	t.Helper()
	ext, err := procurement.Extensions(nil)
	if err != nil {
		t.Fatal(err)
	}
	if wrap != nil {
		for i, h := range ext.BusinessHandlers {
			ext.BusinessHandlers[i] = wrap(h)
		}
	}
	app, objects, _ := projectApplicationAtSQLite(t, source, ext, path)
	f := projectWriterFixture(t, app, objects, ext)
	actor := actorsFromModel(t, f, objects, source, "buyer")
	return purchaseFixture{projectWriteFixture: f, buyer: actor(f.user.TenantID, "buyer", "buyer-user"), viewer: actor(f.user.TenantID, "viewer", "viewer-user"), actorFor: actor}
}

func (p purchaseFixture) actor(role, userID string) principalmodel.Principal {
	return p.actorFor(p.buyer.TenantID, role, userID)
}

func (p purchaseFixture) invoke(actor principalmodel.Principal, action, id, key string, input map[string]any) (actionmodel.ActionInvocationResult, error) {
	return p.app.Actions.Invoke(p.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "purchase", ActionKey: "purchase." + action, RecordID: id, Principal: actor, IdempotencyKey: key, Input: input,
	})
}

func (p purchaseFixture) apply(action, id, key string, input map[string]any) actionmodel.ActionInvocationResult {
	p.t.Helper()
	result, err := p.invoke(p.buyer, action, id, key, input)
	if err != nil || result.InvocationID == "" {
		p.t.Fatalf("%s: code=%q params=%v err=%v result=%+v", action, apperror.CodeOf(err), apperror.ParamsOf(err), err, result)
	}
	return result
}

func lineItem(sku string, quantity, price int) map[string]any {
	return map[string]any{"sku": sku, "quantity": quantity, "unit_cents": price}
}

func purchaseInput() map[string]any {
	return map[string]any{"supplier": "示例供应商", "lines": []any{lineItem("USB", 2, 150), lineItem("SSD", 1, 499700)}}
}

func (p purchaseFixture) lines(orderID string) map[string]recordmodel.Record {
	p.t.Helper()
	out := map[string]recordmodel.Record{}
	for _, line := range p.rows("purchase_line") {
		if line.Data["purchase"] == orderID {
			sku := fmt.Sprint(line.Data["sku"])
			if _, found := out[sku]; found {
				p.t.Fatalf("duplicate SKU: %s", sku)
			}
			out[sku] = line
		}
	}
	return out
}

func (p purchaseFixture) check(id string, revision, total int, skus ...string) {
	p.t.Helper()
	header, err := p.app.Records.GetRecord(p.t.Context(), "purchase", id, p.buyer)
	if err != nil {
		p.t.Fatal(err)
	}
	lines := p.lines(id)
	if fmt.Sprint(header.Data["total_cents"]) != fmt.Sprint(total) || fmt.Sprint(header.Data["revision"]) != fmt.Sprint(revision) || fmt.Sprint(header.Data["line_count"]) != fmt.Sprint(len(skus)) || len(lines) != len(skus) {
		p.t.Fatalf("expected revision=%d total=%d lines=%v, got header=%v count=%d", revision, total, skus, header.Data, len(lines))
	}
	for _, sku := range skus {
		if lines[sku].RecordID == "" {
			p.t.Fatalf("missing %s", sku)
		}
	}
}

func (p purchaseFixture) purchaseID(r actionmodel.ActionInvocationResult) string {
	p.t.Helper()
	data, _ := r.Output["data"].(map[string]any)
	id, _ := data["id"].(string)
	if id == "" {
		p.t.Fatalf("missing purchase ID in receipt: %v", r.Output)
	}
	return id
}

func TestPurchaseDraftLifecycle(t *testing.T) {
	p := purchases(t, nil)
	first := p.apply("open_draft", "", "open", purchaseInput())
	id := p.purchaseID(first)
	replay := p.apply("open_draft", "", "open", purchaseInput())
	if replay.InvocationID != first.InvocationID || p.purchaseID(replay) != id || len(p.rows("purchase")) != 1 || len(p.rows("purchase_line")) != 2 {
		t.Fatal("retry duplicated purchase")
	}
	changed := purchaseInput()
	changed["supplier"] = "另一家供应商"
	if _, err := p.invoke(p.buyer, "open_draft", "", "open", changed); apperror.CodeOf(err) != "backend.idempotency.key_reused" {
		t.Fatalf("idempotency key reused with a different payload: %v", err)
	}
	p.check(id, 1, 500000, "USB", "SSD")
	orders := p.rows("purchase")
	purchaseObservation(t, "T1-P1", map[string]any{
		"purchase_id": orders[0].RecordID, "replay_id": p.purchaseID(replay), "order_count": len(orders),
		"line_count": len(p.rows("purchase_line")), "total_cents": orders[0].Data["total_cents"],
	})
	lines := p.lines(id)
	change := map[string]any{"revision": 1, "changes": map[string]any{
		"add":     []any{lineItem("CPU", 1, 500001)},
		"replace": []any{map[string]any{"id": lines["USB"].RecordID, "item": lineItem("USB", 3, 150)}},
		"remove":  []any{lines["SSD"].RecordID},
	}}
	edit := p.apply("amend_draft", id, "edit", change)
	if again := p.apply("amend_draft", id, "edit", change); again.InvocationID != edit.InvocationID {
		t.Fatal("edit replayed as a new edit")
	}
	p.check(id, 2, 500451, "USB", "CPU")
	if p.lines(id)["USB"].RecordID != lines["USB"].RecordID {
		t.Fatal("updated line was recreated")
	}
	if _, err := p.invoke(p.buyer, "amend_draft", id, "stale", change); apperror.CodeOf(err) != "purchase.revision_conflict" {
		t.Fatalf("stale edit: %v", err)
	}
	keep := p.lines(id)["CPU"]
	p.apply("amend_draft", id, "sparse", map[string]any{"revision": 2, "changes": map[string]any{"remove": []any{lines["USB"].RecordID}}})
	p.check(id, 3, 500001, "CPU")
	if next := p.lines(id)["CPU"]; next.RecordID != keep.RecordID || next.UpdatedAt != keep.UpdatedAt {
		t.Fatal("untouched line was written")
	}
	drop := p.apply("discard_draft", id, "drop", map[string]any{"revision": 3})
	if again := p.apply("discard_draft", id, "drop", map[string]any{"revision": 3}); again.InvocationID != drop.InvocationID {
		t.Fatal("discard replayed as a new operation")
	}
	if len(p.rows("purchase_line")) != 0 {
		t.Fatal("discard left live children")
	}
	row, err := p.app.Records.GetRecord(t.Context(), "purchase", id, p.buyer)
	if err != nil {
		t.Fatalf("expected retained soft-deleted header: %v", err)
	}
	if !row.Deleted || row.Data["status"] != "deleted" || row.Data["deleted_by"] != p.buyer.UserID {
		t.Fatalf("discard left live parent: %v", row.Data)
	}
}

// Inject a validation failure in a specific mutation at the Runtime boundary.
// All planning, validation, persistence and receipt handling stay real.
type purchaseFault struct {
	runtimeext.BusinessHandler
	staged     []string
	invalidate func(int, runtimeext.RecordMutation)
}

type purchaseExecution struct {
	runtimeext.ActionExecution
	fault *purchaseFault
}

func (f *purchaseFault) Invoke(ctx context.Context, exec runtimeext.ActionExecution, input json.RawMessage) (json.RawMessage, error) {
	return f.BusinessHandler.Invoke(ctx, purchaseExecution{exec, f}, input)
}

func (e purchaseExecution) ApplyRecordMutation(ctx context.Context, m runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	e.fault.invalidate(len(e.fault.staged), m)
	written, err := e.ActionExecution.ApplyRecordMutation(ctx, m)
	if err == nil {
		e.fault.staged = append(e.fault.staged, m.ObjectKey)
	}
	return written, err
}

func TestPurchaseDraftRollback(t *testing.T) {
	var fault *purchaseFault
	p := purchases(t, func(h runtimeext.BusinessHandler) runtimeext.BusinessHandler {
		if h.Descriptor().ActionKey != "purchase.open_draft" {
			return h
		}
		fault = &purchaseFault{BusinessHandler: h, invalidate: func(staged int, m runtimeext.RecordMutation) {
			if staged == 2 && m.ObjectKey == "purchase_line" {
				m.Fields["quantity"] = 0
			}
		}}
		return fault
	})
	bad := purchaseInput()
	bad["lines"].([]any)[1] = lineItem("SSD", 0, 200)
	if _, err := p.invoke(p.buyer, "open_draft", "", "invalid", bad); apperror.CodeOf(err) != "purchase.invalid_line" || len(fault.staged) > 0 {
		t.Fatalf("invalid second line: %v", err)
	}
	if _, err := p.invoke(p.buyer, "open_draft", "", "rollback", purchaseInput()); err == nil || !slices.Equal(fault.staged, []string{"purchase", "purchase_line"}) {
		t.Fatalf("failed to exercise second planned line: staged=%v err=%v", fault.staged, err)
	}
	if len(p.rows("purchase")) != 0 || len(p.rows("purchase_line")) != 0 {
		t.Fatal("second-line failure persisted a partial draft")
	}
	purchaseObservation(t, "T1-N1", map[string]any{
		"staged_header": fault.staged[0], "staged_line": fault.staged[1],
		"order_count": len(p.rows("purchase")), "line_count": len(p.rows("purchase_line")),
	})
}

func TestPurchaseApprovalLogRollback(t *testing.T) {
	var fault *purchaseFault
	p := purchases(t, func(h runtimeext.BusinessHandler) runtimeext.BusinessHandler {
		if h.Descriptor().ActionKey != "purchase.approve" {
			return h
		}
		fault = &purchaseFault{BusinessHandler: h, invalidate: func(staged int, m runtimeext.RecordMutation) {
			if staged == 1 && m.ObjectKey == "purchase_decision" {
				m.Fields["actor"] = ""
			}
		}}
		return fault
	})
	p.publish(0, 500000)
	id := p.openAmount("log-failure", 500001)
	p.apply("submit", id, "submit-log", purchaseRevision(1))
	if _, err := p.invoke(p.actor("manager", "manager"), "approve", id, "broken-log", purchaseRevision(2)); err == nil || !slices.Equal(fault.staged, []string{"purchase"}) {
		t.Fatalf("approval log validation did not fail after header mutation: %v %v", err, fault.staged)
	}
	p.terms(id, "pending_manager", 2, 1, 500000, 500001)
	if len(p.rows("purchase_decision")) != 1 {
		t.Fatal("partial approval persisted")
	}
}

func TestPurchaseDraftLineLimit(t *testing.T) {
	p := purchases(t, nil)
	items := make([]any, 100)
	for i := range items {
		items[i] = lineItem(fmt.Sprintf("S%03d", i), 1, 1)
	}
	id := p.purchaseID(p.apply("open_draft", "", "full", map[string]any{"supplier": "A", "lines": items}))
	if _, err := p.invoke(p.buyer, "amend_draft", id, "extra", map[string]any{"revision": 1, "changes": map[string]any{"add": []any{lineItem("EXTRA", 1, 1)}}}); apperror.CodeOf(err) != "purchase.invalid_order" {
		t.Fatalf("101st line: %v", err)
	}
	p.apply("discard_draft", id, "discard", map[string]any{"revision": 1})
	if len(p.rows("purchase_line")) != 0 {
		t.Fatal("partial deletion at page boundary")
	}
}

func TestPurchaseDraftScope(t *testing.T) {
	p := purchases(t, nil)
	if _, err := p.invoke(p.viewer, "open_draft", "", "denied", purchaseInput()); err == nil {
		t.Fatal("reader created a purchase")
	}
	if _, err := p.app.Records.CreateRecord(t.Context(), "purchase", map[string]any{"supplier": "X", "applicant": p.buyer.UserID, "line_count": 1, "total_cents": 1, "revision": 1}, p.buyer); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("raw CRUD bypass: %v", err)
	}
	id := p.purchaseID(p.apply("open_draft", "", "one", purchaseInput()))
	other := p.purchaseID(p.apply("open_draft", "", "two", purchaseInput()))
	foreign := p.lines(other)["USB"].RecordID
	if _, err := p.app.Records.UpdateRecord(t.Context(), "purchase", id, map[string]any{"total_cents": 1}, p.buyer); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("raw header update bypass: %v", err)
	}
	if _, err := p.app.Records.UpdateRecord(t.Context(), "purchase_line", foreign, map[string]any{"quantity": 1}, p.buyer); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("raw line update bypass: %v", err)
	}
	if err := p.app.Records.DeleteRecord(t.Context(), "purchase_line", foreign, p.buyer); apperror.CodeOf(err) != "backend.permission.denied" {
		t.Fatalf("raw line delete bypass: %v", err)
	}

	for _, op := range []string{"remove", "replace"} {
		var row any = foreign
		if op == "replace" {
			row = map[string]any{"id": foreign, "item": lineItem("NEW", 1, 1)}
		}
		_, err := p.invoke(p.buyer, "amend_draft", id, op, map[string]any{"revision": 1, "changes": map[string]any{op: []any{row}}})
		if apperror.CodeOf(err) != "purchase.invalid_line_reference" {
			t.Fatalf("%s foreign line: %v", op, err)
		}
	}
	if _, err := p.invoke(p.viewer, "discard_draft", id, "discard", map[string]any{"revision": 1}); err == nil {
		t.Fatal("reader discarded a purchase")
	}
	p.check(id, 1, 500000, "USB", "SSD")
	p.check(other, 1, 500000, "USB", "SSD")
}

func TestPurchaseDraftConcurrentEdit(t *testing.T) {
	p := purchases(t, nil)
	id := p.purchaseID(p.apply("open_draft", "", "open", purchaseInput()))
	start := make(chan struct{})
	var wait sync.WaitGroup
	results := make(chan error, 2)
	for _, sku := range []string{"new-a", "new-b"} {
		wait.Go(func() {
			<-start
			_, err := p.invoke(p.buyer, "amend_draft", id, sku, map[string]any{"revision": 1, "changes": map[string]any{"add": []any{lineItem(sku, 1, 1)}}})
			results <- err
		})
	}
	close(start)
	wait.Wait()
	close(results)
	success := 0
	for err := range results {
		if err == nil {
			success++
		} else if apperror.CodeOf(err) != "purchase.revision_conflict" {
			t.Fatalf("unexpected conflict: %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("successful edits=%d", success)
	}
	sku := "new-a"
	if _, ok := p.lines(id)[sku]; !ok {
		sku = "new-b"
	}
	p.check(id, 2, 500001, "USB", "SSD", sku)
}
