package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/examples/inventory/trade"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type tradeFixture struct {
	purchaseFixture
	keeper, clerk, auditor principalmodel.Principal
}

func openTrade(t *testing.T, path string, wrap func(runtimeext.BusinessHandler) runtimeext.BusinessHandler) tradeFixture {
	t.Helper()
	source, err := trade.Model()
	if err != nil {
		t.Fatal(err)
	}
	ext, err := trade.Extensions(nil)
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
	p := purchaseFixture{projectWriteFixture: f, buyer: actor(f.user.TenantID, "buyer", "buyer-user"), actorFor: actor}
	return tradeFixture{p, p.actor("keeper", "warehouse"), p.actor("clerk", "sales"), p.actor("auditor", "audit")}
}

func (f tradeFixture) stock(actor principalmodel.Principal, op, id, key string, input map[string]any) (map[string]any, error) {
	r, err := f.app.Actions.Invoke(f.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "stock", ActionKey: "stock." + op, RecordID: id, Principal: actor, IdempotencyKey: key, Input: input,
	})
	if err != nil {
		return nil, err
	}
	data, ok := r.Output["data"].(map[string]any)
	if !ok || r.Status != "success" {
		return nil, fmt.Errorf("invalid stock.%s receipt %v", op, r)
	}
	return data, nil
}

func (f tradeFixture) runStock(actor principalmodel.Principal, op, id, key string, in map[string]any) map[string]any {
	f.t.Helper()
	data, err := f.stock(actor, op, id, key, in)
	if err != nil {
		f.t.Fatalf("%s as %s: %s %v %v", op, actor.RoleKey, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	return data
}

func (f tradeFixture) rejectStock(actor principalmodel.Principal, op, id, key string, in map[string]any, code string) {
	f.t.Helper()
	data, err := f.stock(actor, op, id, key, in)
	if err == nil || code != "" && apperror.CodeOf(err) != code {
		f.t.Fatalf("expected %s to fail (%s): %s %v %v", key, code, apperror.CodeOf(err), err, data)
	}
}

func (f tradeFixture) draft(key string, unit int) map[string]any {
	f.t.Helper()
	id := f.purchaseID(f.apply("open_draft", "", key, map[string]any{
		"supplier": "示例供应商", "lines": []any{lineItem("USB", 10, unit), lineItem("SSD", 1, 500000)},
	}))
	return map[string]any{"purchase_id": id, "line_id": f.lines(id)["USB"].RecordID}
}

func (f tradeFixture) approve(line map[string]any) {
	f.t.Helper()
	id := line["purchase_id"].(string)
	f.apply("submit", id, "submit-"+id, purchaseRevision(1))
	f.perform(f.actor("manager", "manager"), "approve", id, "approve-"+id, purchaseRevision(2))
}

func (f tradeFixture) card(line map[string]any) string {
	f.t.Helper()
	r := f.runStock(f.keeper, "register", "", "register", line)
	id, _ := r["id"].(string)
	if id == "" {
		f.t.Fatalf("missing stock ID: %v", r)
	}
	return id
}

func (f tradeFixture) auditStock(id, key string, received, available, held, consumed, returned, reservations, moves int) {
	f.t.Helper()
	data := f.runStock(f.auditor, "reconcile", id, key, map[string]any{})
	cost := func(n int) string { return fmt.Sprintf("%d.%02d", n*125/100, n*125%100) }
	want := map[string]any{
		"received": received, "available": available, "held": held, "consumed": consumed, "returned": returned,
		"reservations": reservations, "movements": moves, "held_value": cost(held), "consumed_value": cost(consumed),
	}
	if received > 0 {
		want["received_value"] = cost(received)
	}
	for k, v := range want {
		if fmt.Sprint(data[k]) != fmt.Sprint(v) {
			f.t.Fatalf("%s: expected %s=%v got %v", key, k, v, data)
		}
	}
	f.t.Logf("%s: %v", key, data)
}

func saleInput(request string, qty int) map[string]any {
	return map[string]any{"request_no": request, "quantity": qty, "ttl_seconds": 3600}
}

func goodsReturn(request, number string, qty int) map[string]any {
	return map[string]any{"request_no": request, "return_no": number, "quantity": qty}
}

func TestTradeReceiptScope(t *testing.T) {
	f := openTrade(t, filepath.Join(t.TempDir(), "trade.db"), nil)
	f.publish(0, 500000)
	line := f.draft("first", 125)
	f.rejectStock(f.keeper, "register", "", "draft", line, "stock.purchase_not_approved")
	f.approve(line)
	f.rejectStock(f.buyer, "register", "", "buyer-card", line, "")
	f.rejectStock(f.keeper, "open", "", "opening", lineItem("USB", 9, 125), "")
	id := f.card(line)
	f.auditStock(id, "empty", 0, 0, 0, 0, 0, 0, 0)
	f.rejectStock(f.clerk, "receive", id, "clerk-receive", line, "")
	f.rejectStock(f.actorFor("other-tenant", "keeper", "warehouse"), "register", "", "other", line, "")
	f.rejectStock(f.keeper, "receive", id, "override", map[string]any{
		"purchase_id": line["purchase_id"], "line_id": line["line_id"], "quantity": 999,
	}, "")
	order := line["purchase_id"].(string)
	f.rejectStock(f.keeper, "receive", id, "other-sku", map[string]any{
		"purchase_id": order, "line_id": f.lines(order)["SSD"].RecordID,
	}, "stock.supply_mismatch")
	other := f.draft("second", 200)
	f.rejectStock(f.keeper, "receive", id, "not-approved", other, "stock.purchase_not_approved")
	f.approve(other)
	f.rejectStock(f.keeper, "receive", id, "other-order", map[string]any{
		"purchase_id": order, "line_id": other["line_id"],
	}, "stock.supply_mismatch")
	f.rejectStock(f.keeper, "receive", id, "other-cost", other, "stock.supply_mismatch")
	f.auditStock(id, "still-empty", 0, 0, 0, 0, 0, 0, 0)
	first := f.runStock(f.keeper, "receive", id, "in", line)
	replay := f.runStock(f.keeper, "receive", id, "in-again", line)
	if first["entry"] == nil || first["entry"] != replay["entry"] {
		t.Fatalf("receipt changed: %v %v", first, replay)
	}
	more := f.draft("third", 125)
	f.approve(more)
	f.runStock(f.keeper, "receive", id, "more", more)
	f.auditStock(id, "two-lines", 20, 20, 0, 0, 0, 0, 2)
}

type tradeResult struct {
	data map[string]any
	err  error
}

func tradeRace(n int, run func(int) (map[string]any, error)) []tradeResult {
	start := make(chan struct{})
	ready, done := make(chan struct{}, n), make(chan struct{}, n)
	results := make([]tradeResult, n)
	for i := range n {
		go func() {
			ready <- struct{}{}
			<-start
			results[i].data, results[i].err = run(i)
			done <- struct{}{}
		}()
	}
	for range n {
		<-ready
	}
	close(start)
	for range n {
		<-done
	}
	return results
}

func TestTradeConcurrentSalesAndReturns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trade.db")
	var id string
	var line map[string]any
	var originalEntry any
	t.Run("sell", func(t *testing.T) {
		f := openTrade(t, path, nil)
		f.publish(0, 500000)
		line = f.draft("draft", 125)
		f.approve(line)
		id = f.card(line)
		receipts := tradeRace(8, func(i int) (map[string]any, error) {
			return f.stock(f.keeper, "receive", id, fmt.Sprintf("receive-%d", i), line)
		})
		originalEntry = receipts[0].data["entry"]
		for _, r := range receipts {
			if r.err != nil || originalEntry == nil || r.data["entry"] != originalEntry {
				t.Fatalf("different receipts for the same line: %v %v", r.data, r.err)
			}
		}
		f.auditStock(id, "received-once", 10, 10, 0, 0, 0, 0, 1)
		clerks := make([]principalmodel.Principal, 20)
		for i := range clerks {
			clerks[i] = f.actor("clerk", fmt.Sprintf("sales-%d", i))
		}
		sales := tradeRace(len(clerks), func(i int) (map[string]any, error) {
			key := fmt.Sprintf("sale-%d", i)
			return f.stock(clerks[i], "reserve", id, key, saleInput(key, 1))
		})
		var winners []int
		for i, r := range sales {
			if r.err == nil {
				winners = append(winners, i)
			} else if apperror.CodeOf(r.err) != "stock.insufficient" {
				t.Fatalf("unexpected failure: %v %s", r.err, apperror.CodeOf(r.err))
			}
		}
		if len(winners) != 10 {
			t.Fatalf("expected 10 winners, got %v", winners)
		}
		f.auditStock(id, "held", 10, 0, 10, 0, 0, 10, 11)
		confirmed := tradeRace(len(winners), func(i int) (map[string]any, error) {
			index := winners[i]
			key := fmt.Sprintf("sale-%d", index)
			return f.stock(clerks[index], "confirm", id, "confirm-"+key, map[string]any{"request_no": key})
		})
		for _, r := range confirmed {
			if r.err != nil || r.data["state"] != "consumed" {
				t.Fatalf("confirmation failed: %v %v", r.err, r.data)
			}
		}
		f.auditStock(id, "sold", 10, 0, 0, 10, 0, 10, 21)
		sale := fmt.Sprintf("sale-%d", winners[0])
		returns := tradeRace(8, func(i int) (map[string]any, error) {
			key := fmt.Sprintf("return-%d", i)
			return f.stock(f.keeper, "return", id, key, goodsReturn(sale, key, 1))
		})
		n := 0
		for _, r := range returns {
			if r.err == nil {
				n++
			} else if apperror.CodeOf(r.err) != "stock.return_exceeds_shipment" {
				t.Fatalf("unexpected return error: %v %s", r.err, apperror.CodeOf(r.err))
			}
		}
		if n != 1 {
			t.Fatalf("returned one item %d times", n)
		}
		f.auditStock(id, "returned-once", 10, 1, 0, 9, 1, 10, 22)
	})
	if t.Failed() {
		return
	}
	t.Run("reopen", func(t *testing.T) {
		f := openTrade(t, path, nil)
		replay := f.runStock(f.keeper, "receive", id, "after-reopen", line)
		if replay["entry"] != originalEntry {
			t.Fatalf("receipt changed on reopen: %v", replay)
		}
		f.auditStock(id, "reopened", 10, 1, 0, 9, 1, 10, 22)
		f.runStock(f.clerk, "reserve", id, "again", saleInput("resale", 1))
		f.runStock(f.clerk, "confirm", id, "shipped", map[string]any{"request_no": "resale"})
		f.auditStock(id, "resold", 10, 0, 0, 10, 1, 11, 24)
	})
}

func TestTradePartialReturns(t *testing.T) {
	f := openTrade(t, filepath.Join(t.TempDir(), "trade.db"), nil)
	f.publish(0, 500000)
	line := f.draft("draft", 125)
	f.approve(line)
	id := f.card(line)
	f.runStock(f.keeper, "receive", id, "in", line)
	f.runStock(f.clerk, "reserve", id, "book", saleInput("S1", 6))
	partial := goodsReturn("S1", "R1", 2)
	f.rejectStock(f.keeper, "return", id, "before", partial, "stock.not_shipped")
	sale := map[string]any{"request_no": "S1"}
	f.runStock(f.clerk, "confirm", id, "out", sale)
	f.rejectStock(f.clerk, "release", id, "release-after-sale", sale, "stock.already_settled")
	f.rejectStock(f.clerk, "return", id, "unauthorized", partial, "")
	first := f.runStock(f.keeper, "return", id, "partial", partial)
	f.auditStock(id, "part", 10, 6, 0, 4, 2, 1, 4)
	f.rejectStock(f.keeper, "return", id, "changed", goodsReturn("S1", "R1", 1), "stock.request_conflict")
	f.rejectStock(f.keeper, "return", id, "excess", goodsReturn("S1", "R2", 5), "stock.return_exceeds_shipment")
	f.runStock(f.keeper, "return", id, "rest", goodsReturn("S1", "R2", 4))
	replay := f.runStock(f.keeper, "return", id, "partial-again", partial)
	if first["entry"] == nil || first["entry"] != replay["entry"] {
		t.Fatalf("return receipt changed: %v %v", first, replay)
	}
	f.runStock(f.clerk, "confirm", id, "again", sale)
	f.rejectStock(f.keeper, "return", id, "too-many", goodsReturn("S1", "R3", 1), "stock.return_exceeds_shipment")
	f.auditStock(id, "all", 10, 10, 0, 0, 6, 1, 5)
}

// Fail only the last append, after the actual Runtime accepted both the
// conditional writes and the ledger posting in the current transaction.
type tradeFault struct {
	runtimeext.BusinessHandler
	staged []string
}

type tradeFaultExecution struct {
	runtimeext.ActionExecution
	fault *tradeFault
}

func (f *tradeFault) Invoke(ctx context.Context, exec runtimeext.ActionExecution, in json.RawMessage) (json.RawMessage, error) {
	return f.BusinessHandler.Invoke(ctx, tradeFaultExecution{exec, f}, in)
}

func (e tradeFaultExecution) StageLedgerEntry(ctx context.Context, r runtimeext.LedgerEntryRequest) (runtimeext.LedgerReceipt, error) {
	out, err := runtimeext.StageLedgerEntry(ctx, e.ActionExecution, r)
	if err == nil && out.EntryID != "" && !out.Replayed {
		e.fault.staged = append(e.fault.staged, r.Direction)
	}
	return out, err
}

func (e tradeFaultExecution) ApplyRecordMutation(ctx context.Context, m runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	if m.ObjectKey == "stock_move" {
		m.Fields["quantity"] = 0
	}
	out, err := e.ActionExecution.ApplyRecordMutation(ctx, m)
	if err == nil {
		e.fault.staged = append(e.fault.staged, m.ObjectKey)
	}
	return out, err
}

func TestTradeRollback(t *testing.T) {
	for _, op := range []string{"receive", "return"} {
		t.Run(op, func(t *testing.T) {
			var fault *tradeFault
			f := openTrade(t, filepath.Join(t.TempDir(), "trade.db"), func(h runtimeext.BusinessHandler) runtimeext.BusinessHandler {
				if h.Descriptor().ActionKey == "stock."+op {
					fault = &tradeFault{BusinessHandler: h}
					return fault
				}
				return h
			})
			f.publish(0, 500000)
			line := f.draft("draft", 125)
			f.approve(line)
			id := f.card(line)
			if op == "receive" {
				f.rejectStock(f.keeper, op, id, "fail", line, "")
				if !slices.Equal(fault.staged, []string{"stock", "increase"}) {
					t.Fatalf("failed before receipt was staged: %v", fault.staged)
				}
				f.auditStock(id, "no-receipt", 0, 0, 0, 0, 0, 0, 0)
				return
			}
			f.runStock(f.keeper, "receive", id, "in", line)
			f.runStock(f.clerk, "reserve", id, "book", saleInput("S1", 6))
			f.runStock(f.clerk, "confirm", id, "out", map[string]any{"request_no": "S1"})
			f.rejectStock(f.keeper, op, id, "fail", goodsReturn("S1", "R1", 2), "")
			if !slices.Equal(fault.staged, []string{"stock_hold", "stock", "decrease"}) {
				t.Fatalf("failed before return was staged: %v", fault.staged)
			}
			f.auditStock(id, "no-return", 10, 4, 0, 6, 0, 1, 3)
		})
	}
}

// Use only IDs returned to the HTTP client. No test store lookup, seeded
// stock, or direct record mutation is needed to complete the business flow.
func TestTradeHTTP(t *testing.T) {
	f := openTrade(t, filepath.Join(t.TempDir(), "trade.db"), nil)
	read := func(body string, into any) {
		t.Helper()
		var receipt struct {
			Output json.RawMessage `json:"output"`
		}
		if err := json.Unmarshal([]byte(body), &receipt); err != nil {
			t.Fatalf("invalid response %v: %s", err, body)
		}
		if err := json.Unmarshal(receipt.Output, into); err != nil {
			t.Fatalf("invalid output %v: %s", err, body)
		}
	}
	f.post(f.actor("rule_admin", "rules"), "actions/purchase.publish_rule", "rule", map[string]any{"expected_version": 0, "limit_cents": 500000}, 200)
	var order struct {
		ID    string   `json:"id"`
		Lines []string `json:"added_ids"`
	}
	read(f.post(f.buyer, "actions/purchase.open_draft", "open", map[string]any{
		"supplier": "示例供应商", "lines": []any{lineItem("USB", 10, 125), lineItem("SSD", 1, 500000)},
	}, 200), &order)
	if order.ID == "" || len(order.Lines) != 2 {
		t.Fatalf("incomplete draft: %+v", order)
	}
	line := map[string]any{"purchase_id": order.ID, "line_id": order.Lines[0]}
	path := "items/" + order.ID + "/actions/purchase."
	f.post(f.buyer, path+"submit", "submit", purchaseRevision(1), 200)
	if code := f.postRecord(f.keeper, "stock", "actions/stock.register", "pending", line, 409); code != "stock.purchase_not_approved" {
		t.Fatal(code)
	}
	f.post(f.actor("manager", "manager"), path+"approve", "approve", purchaseRevision(2), 200)
	var card struct {
		ID string `json:"id"`
	}
	read(f.postRecord(f.keeper, "stock", "actions/stock.register", "card", line, 200), &card)
	if card.ID == "" {
		t.Fatal("missing card")
	}
	post := func(actor principalmodel.Principal, op, key string, data map[string]any, status int) string {
		t.Helper()
		return f.postRecord(actor, "stock", "items/"+card.ID+"/actions/stock."+op, key, data, status)
	}
	if code := post(f.clerk, "receive", "forbidden", line, 403); code != "backend.action.permission_denied" {
		t.Fatal(code)
	}
	post(f.keeper, "receive", "receive", line, 200)
	post(f.keeper, "receive", "receive", line, 200)
	post(f.clerk, "reserve", "reserve", saleInput("S", 6), 200)
	post(f.clerk, "confirm", "ship", map[string]any{"request_no": "S"}, 200)
	post(f.keeper, "return", "back", goodsReturn("S", "R", 2), 200)
	if code := post(f.keeper, "return", "excess", goodsReturn("S", "R2", 5), 409); code != "stock.return_exceeds_shipment" {
		t.Fatal(code)
	}
	var report map[string]any
	read(post(f.auditor, "reconcile", "audit", map[string]any{}, 200), &report)
	for k, v := range map[string]any{"available": 6, "held": 0, "consumed": 4, "returned": 2, "received": 10, "movements": 4, "received_value": "12.50", "consumed_value": "5.00"} {
		if fmt.Sprint(report[k]) != fmt.Sprint(v) {
			t.Fatalf("expected %s=%v, got %v", k, v, report)
		}
	}
	t.Logf("HTTP report: %v", report)
}
