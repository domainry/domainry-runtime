package integrationtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
)

const refundProject = `{
 "schema_version":"1",
 "project":{"key":"payments","name":"Payments","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "payment":{"name":"Payment","fields":{"paid":"currency!;min=0","capacity":"integer!=10;min=0"},
    "field_policies":{"paid":{"numeric":{"precision":22,"scale":2,"currency_code":"CNY"}}}},
  "refund":{"name":"Refund","fields":{"payment":"relation!->payment","amount":"currency!;min=0","status":"select![pending|posted|void|deleted]=pending","deleted_at":"datetime","deleted_by":"text"},
    "lifecycle_policy":{"mode":"soft_delete_only","restore_status":"pending"},
    "field_policies":{"amount":{"numeric":{"precision":23,"scale":3,"currency_code":"CNY"}}},
    "constraints":{
     "paid_limit":{"related_aggregate":{"relation_field":"payment","aggregate":"sum","value_field":"amount","limit_field":"paid","status_field":"status","included_statuses":["pending","posted"]}},
     "count_limit":{"related_aggregate":{"relation_field":"payment","aggregate":"count","limit_field":"capacity","status_field":"status","included_statuses":["pending","posted"]}}
    }},
  "refund_log":{"name":"Log","fields":{"note":"text!","reference":"text!;unique"},
    "field_policies":{"reference":{"generated_code":{"prefix":"LOG"}}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

const aggregateConflict = "backend.policy.related_aggregate_invariant"

func refundRow(parent, amount string) map[string]any {
	return map[string]any{"payment": parent, "amount": amount}
}

func TestProjectAggregateConcurrentRefunds(t *testing.T) {
	f := newProjectWriteFixture(t, refundProject)
	id := f.create("payment", map[string]any{"paid": "100.00"})
	ctx := t.Context()
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := f.app.Records.CreateRecord(ctx, "refund", refundRow(id, "60"), f.user)
			results <- err
		}()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-results; err == nil {
			wins++
		} else if apperror.CodeOf(err) != aggregateConflict {
			t.Errorf("unexpected loser: %q %v", apperror.CodeOf(err), err)
		}
	}
	rows := f.rows("refund")
	if wins != 1 || len(rows) != 1 || rows[0].Data["amount"] != "60.000" {
		t.Fatalf("wins=%d rows=%v", wins, rows)
	}
}

func TestProjectAggregateMovesParentLimitsAndRestore(t *testing.T) {
	f := newProjectWriteFixture(t, refundProject)
	ctx := t.Context()
	left := f.create("payment", map[string]any{"paid": "100", "capacity": 2})
	right := f.create("payment", map[string]any{"paid": "50"})
	a := f.create("refund", refundRow(left, "60"))
	b := f.create("refund", refundRow(left, "40"))
	conflict := func(err error, rule string) {
		t.Helper()
		info := fmt.Sprint(apperror.ParamsOf(err), err)
		if apperror.CodeOf(err) != aggregateConflict || !strings.Contains(info, rule) || strings.Contains(info, left) || strings.Contains(info, right) {
			t.Fatalf("expected %s without related IDs, got %q %s", rule, apperror.CodeOf(err), info)
		}
	}
	conflict(f.update("payment", left, map[string]any{"paid": "99.99"}), "paid_limit")
	conflict(f.update("payment", left, map[string]any{"capacity": 1}), "count_limit")
	f.expect("payment", left, "paid", "100.00")
	conflict(f.update("refund", a, map[string]any{"payment": right}), "paid_limit")
	f.expect("refund", a, "payment", left)
	if err := f.update("refund", b, map[string]any{"payment": right}); err != nil {
		t.Fatal(err)
	}
	if err := f.update("payment", left, map[string]any{"paid": "60"}); err != nil {
		t.Fatal(err)
	}
	conflict(f.update("refund", b, map[string]any{"amount": "50.001"}), "paid_limit")
	if err := f.update("refund", b, map[string]any{"amount": "75", "status": "void"}); err != nil {
		t.Fatal(err)
	}
	conflict(f.update("refund", b, map[string]any{"status": "posted"}), "paid_limit")
	f.expect("refund", b, "status", "void")
	if err := f.app.Records.DeleteRecord(ctx, "refund", a, f.user); err != nil {
		t.Fatal(err)
	}
	replacement := f.create("refund", refundRow(left, "60"))
	_, err := f.app.Records.RestoreRecord(ctx, "refund", a, f.user)
	conflict(err, "paid_limit")
	if err := f.app.Records.DeleteRecord(ctx, "refund", replacement, f.user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.Records.RestoreRecord(ctx, "refund", a, f.user); err != nil {
		t.Fatal(err)
	}
}

func TestProjectAggregateExactAmountsAndReplay(t *testing.T) {
	f := newProjectWriteFixture(t, refundProject)
	ctx := t.Context()
	id := f.create("payment", map[string]any{"paid": "9007199254740993.12"})
	input := refundRow(id, "9007199254740993.119")
	saved, err := f.app.Records.CreateRecordIdempotent(ctx, "refund", input, "large", f.user)
	if err != nil {
		t.Fatal(err)
	}
	if _, mutated := input["status"]; mutated {
		t.Fatal("create defaults mutated original request")
	}
	replay, err := f.app.Records.CreateRecordIdempotent(ctx, "refund", input, "large", f.user)
	if err != nil || replay.RecordID != saved.RecordID {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	f.create("refund", refundRow(id, "0.001"))
	for range 2 {
		_, err = f.app.Records.CreateRecordIdempotent(ctx, "refund", refundRow(id, "0.001"), "over", f.user)
		requireRefundLimit(t, err, "paid_limit")
	}
	if rows := f.rows("refund"); len(rows) != 2 {
		t.Fatalf("stored %d refunds", len(rows))
	}
}

func requireRefundLimit(t *testing.T, err error, rule string) {
	t.Helper()
	params := apperror.ParamsOf(err)
	if apperror.KindOf(err) != apperror.KindConflict || apperror.CodeOf(err) != aggregateConflict ||
		params["policy"] != "refund.related_aggregate."+rule || params["object"] != "refund" || len(params) != 2 {
		t.Fatalf("expected refund %s conflict, got %q params=%v", rule, apperror.CodeOf(err), params)
	}
}

func TestProjectAggregateParentLimitFailureReplay(t *testing.T) {
	f := newProjectWriteFixture(t, refundProject)
	id := f.create("payment", map[string]any{"paid": "100", "capacity": 2})
	f.create("refund", refundRow(id, "30"))
	release := f.create("refund", refundRow(id, "40"))
	reduce := func(key string) error {
		_, err := f.app.Records.UpdateRecordIdempotent(t.Context(), "payment", id, map[string]any{"capacity": 1}, key, f.user)
		return err
	}
	requireRefundLimit(t, reduce("reduce"), "count_limit")
	if err := f.update("refund", release, map[string]any{"status": "void"}); err != nil {
		t.Fatal(err)
	}
	requireRefundLimit(t, reduce("reduce"), "count_limit")
	f.expect("payment", id, "capacity", int64(2))
	if err := reduce("fresh"); err != nil {
		t.Fatal(err)
	}
	f.expect("payment", id, "capacity", int64(1))
}

func TestProjectAggregateImportRollsBackAndReplaysBatch(t *testing.T) {
	ctx := t.Context()
	f := newProjectWriteFixture(t, refundProject)
	id := f.create("payment", map[string]any{"paid": "100"})
	csv := func(second string) []byte {
		return []byte("payment,amount\n" + id + ",60.00\n" + id + "," + second + "\n")
	}
	_, err := f.app.Records.ApplyImport(ctx, "refund", csv("60"), f.user)
	if apperror.CodeOf(err) != aggregateConflict || len(f.rows("refund")) != 0 {
		t.Fatalf("ordinary over-limit import: %v", err)
	}
	for range 2 {
		result, ok, err := f.app.Records.ApplyImportIdempotent(ctx, "refund", csv("50"), "over", f.user)
		requireRefundLimit(t, err, "paid_limit")
		if ok || result.Created != 0 || len(f.rows("refund")) != 0 {
			t.Fatalf("failed import returned or stored rows: %+v replay=%v", result, ok)
		}
	}
	if _, _, err := f.app.Records.ApplyImportIdempotent(ctx, "refund", csv("40"), "over", f.user); apperror.CodeOf(err) != idempotency.ErrorCodeKeyReused {
		t.Fatalf("changed batch reused a failed receipt: %q", apperror.CodeOf(err))
	}
	for i := range 2 {
		result, replayed, err := f.app.Records.ApplyImportIdempotent(ctx, "refund", csv("40"), "fits", f.user)
		if err != nil || replayed != (i == 1) || result.Created != 2 || len(f.rows("refund")) != 2 {
			t.Fatalf("import %d: %v %v %v", i, result.Created, replayed, err)
		}
	}
}
