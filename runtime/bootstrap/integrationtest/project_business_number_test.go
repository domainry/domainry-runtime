package integrationtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

const businessNumberProject = `{"schema_version":"1","project":{"key":"orders","name":"Orders","time_zone":"Asia/Shanghai","initial_tenant_administrator_role":"admin"},"objects":{"purchase":{"name":"Purchase","fields":{"number":"text!;unique","note":"text"}}},"roles":{"admin":{"name":"Admin","permissions":[]}}}`

type purchaseNumberAction struct{ failNext *atomic.Bool }

func (purchaseNumberAction) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "purchase.reserve", ObjectKey: "purchase", Kind: runtimeext.HandlerKindObjectOperation,
		InputType: "example.com/orders.ReserveInput", OutputType: "example.com/orders.ReserveOutput", HandlerRevision: "1",
		BusinessNumber:     &runtimeext.BusinessNumberCapability{Prefix: "PO", Period: runtimeext.BusinessNumberPeriodDay, Width: 5},
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityCreate}}},
	}
}

func (h purchaseNumberAction) Invoke(ctx context.Context, execution runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	number, err := runtimeext.AllocateBusinessNumber(ctx, execution, runtimeext.BusinessNumberRequest{})
	if err != nil {
		return nil, err
	}
	if h.failNext != nil && h.failNext.Swap(false) {
		return nil, errors.New("business handler deliberately failed")
	}
	record, err := execution.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: "purchase", Fields: map[string]any{"number": number.Value, "note": "created"}})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"number": number.Value, "record_id": record.Record.ID})
}

func invokePurchaseNumber(f projectWriteFixture, key string) (actionmodel.ActionInvocationResult, error) {
	return f.app.Actions.Invoke(f.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "purchase", ActionKey: "purchase.reserve", Principal: f.user, IdempotencyKey: key, Input: map[string]any{},
	})
}

func TestProjectBusinessNumberIsTransactionalAndReplaySafe(t *testing.T) {
	f := newProjectWriteFixture(t, businessNumberProject, purchaseNumberAction{})
	first, err := invokePurchaseNumber(f, "reserve-1")
	if err != nil {
		t.Fatalf("first invocation error=%#v cause=%v code=%s params=%v", err, errors.Unwrap(err), apperror.CodeOf(err), apperror.ParamsOf(err))
	}
	firstData := first.Output["data"].(map[string]any)
	if firstData["number"] != "PO-"+todayInRuntimeUTC()+"-00001" {
		t.Fatalf("first output=%#v", first.Output)
	}
	replay, err := invokePurchaseNumber(f, "reserve-1")
	if err != nil {
		t.Fatalf("replay error=%v", err)
	}
	replayData := replay.Output["data"].(map[string]any)
	if replay.InvocationID != first.InvocationID || replayData["number"] != firstData["number"] {
		t.Fatalf("replay=%#v err=%v", replay, err)
	}
	second, err := invokePurchaseNumber(f, "reserve-2")
	if err != nil {
		t.Fatalf("second error=%v", err)
	}
	secondData := second.Output["data"].(map[string]any)
	if secondData["number"] != "PO-"+todayInRuntimeUTC()+"-00002" {
		t.Fatalf("second=%#v err=%v", second, err)
	}
	rows := f.rows("purchase")
	if len(rows) != 2 || rows[0].Data["number"] == rows[1].Data["number"] {
		t.Fatalf("unexpected purchase rows=%+v", rows)
	}
}

func TestProjectBusinessNumberConcurrentAllocationsDoNotRepeat(t *testing.T) {
	const count = 8
	f := newProjectWriteFixture(t, businessNumberProject, purchaseNumberAction{})
	start := make(chan struct{})
	results := make(chan actionmodel.ActionInvocationResult, count)
	errorsByCall := make(chan error, count)
	for index := 0; index < count; index++ {
		go func(index int) {
			<-start
			result, err := invokePurchaseNumber(f, fmt.Sprintf("reserve-concurrent-%d", index))
			results <- result
			errorsByCall <- err
		}(index)
	}
	close(start)
	values := map[string]bool{}
	for range count {
		if err := <-errorsByCall; err != nil {
			t.Fatalf("concurrent allocation error=%#v cause=%v", err, errors.Unwrap(err))
		}
		result := <-results
		data, ok := result.Output["data"].(map[string]any)
		if !ok {
			t.Fatalf("missing concurrent output=%#v", result.Output)
		}
		value, ok := data["number"].(string)
		if !ok || values[value] {
			t.Fatalf("duplicate or invalid business number %q", value)
		}
		values[value] = true
	}
	if len(f.rows("purchase")) != count || len(values) != count {
		t.Fatalf("rows=%d values=%d", len(f.rows("purchase")), len(values))
	}
}

func TestProjectBusinessNumberFailureRollsBackSequenceHead(t *testing.T) {
	failNext := &atomic.Bool{}
	f := newProjectWriteFixture(t, businessNumberProject, purchaseNumberAction{failNext: failNext})
	failNext.Store(true)
	if _, err := invokePurchaseNumber(f, "reserve-failed"); err == nil {
		t.Fatal("expected failed business number action")
	}
	result, err := invokePurchaseNumber(f, "reserve-after-failure")
	if err != nil {
		t.Fatal(err)
	}
	data := result.Output["data"].(map[string]any)
	if data["number"] != "PO-"+todayInRuntimeUTC()+"-00001" {
		t.Fatalf("rollback did not restore sequence head: %#v", data)
	}
}

func todayInRuntimeUTC() string {
	return time.Now().UTC().Format("20060102")
}
