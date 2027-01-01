package integrationtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

type refundRebalanceInput struct {
	Release      string `json:"release"`
	Amount       string `json:"amount"`
	ReleaseFirst bool   `json:"release_first"`
}

type rebalanceRefunds struct{}

func (rebalanceRefunds) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "payment.rebalance", ObjectKey: "payment", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/payments.Rebalance", OutputType: "example.com/payments.Receipt",
		PayloadFields: runtimeext.TypedPayloadFields[refundRebalanceInput](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "refund", Operations: []string{runtimeext.ObjectCapabilityCreate, runtimeext.ObjectCapabilityUpdate}},
			{ObjectKey: "refund_log", Operations: []string{runtimeext.ObjectCapabilityCreate}},
		},
	}
}

func (rebalanceRefunds) Invoke(ctx context.Context, exec runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	var in refundRebalanceInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	add := runtimeext.RecordMutation{Operation: runtimeext.MutationCreate, ObjectKey: "refund", Fields: refundRow(exec.Identity().RecordID, in.Amount)}
	release := runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: "refund", RecordID: in.Release, Fields: map[string]any{"status": "void"}}
	work := []runtimeext.RecordMutation{{Operation: runtimeext.MutationCreate, ObjectKey: "refund_log", Fields: map[string]any{"note": "rebalance"}}, add, release}
	if in.ReleaseFirst {
		work[1], work[2] = work[2], work[1]
	}
	for _, m := range work {
		if _, err := exec.ApplyRecordMutation(ctx, m); err != nil {
			return nil, err
		}
	}
	return json.RawMessage(`{"applied":true}`), nil
}

func TestProjectAggregateActionChecksFinalSetBeforeReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, amount         string
		releaseFirst, reject bool
	}{
		{"add_first", "40.000", false, false}, {"release_first", "40.000", true, false},
		{"over_after_release", "40.001", false, true}, {"over_release_first", "40.001", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectWriteFixture(t, refundProject, rebalanceRefunds{})
			payment := f.create("payment", map[string]any{"paid": "100.00", "capacity": 2})
			f.create("refund", refundRow(payment, "60"))
			release := f.create("refund", refundRow(payment, "30"))
			invoke := func() (actionmodel.ActionInvocationResult, error) {
				return f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
					ObjectKey: "payment", RecordID: payment, ActionKey: "payment.rebalance", Principal: f.user, IdempotencyKey: "net",
					Input: map[string]any{"release": release, "amount": tc.amount, "release_first": tc.releaseFirst},
				})
			}
			first, err := invoke()
			if tc.reject {
				requireRefundLimit(t, err, "paid_limit")
				second, err := invoke()
				requireRefundLimit(t, err, "paid_limit")
				for _, result := range []actionmodel.ActionInvocationResult{first, second} {
					if result.Status != "failed" || result.Retryable || result.Record != nil || result.Output != nil || result.Object != nil {
						t.Fatalf("failed execution gave success receipt: %+v", result)
					}
				}
				f.expect("refund", release, "status", "pending")
				if len(f.rows("refund_log")) != 0 || len(f.rows("refund")) != 2 {
					t.Fatal("failed action leaked rows")
				}
				return
			}
			if err != nil {
				t.Fatalf("valid final set rejected: %q %v", apperror.CodeOf(err), err)
			}
			before := f.rows("refund_log")
			if len(before) != 1 {
				t.Fatalf("expected one log, got %d", len(before))
			}
			code, _ := before[0].Data["reference"].(string)
			if !strings.HasPrefix(code, "LOG-") {
				t.Fatalf("missing generated action code %q", code)
			}
			second, err := invoke()
			if err != nil || first.InvocationID == "" || first.InvocationID != second.InvocationID {
				t.Fatalf("replay %q %q %v", first.InvocationID, second.InvocationID, err)
			}
			f.expect("refund_log", before[0].RecordID, "reference", code)
			f.expect("refund", release, "status", "void")
			if len(f.rows("refund_log")) != 1 || len(f.rows("refund")) != 3 {
				t.Fatal("action did not commit exactly once")
			}
			if err := f.update("payment", payment, map[string]any{"paid": "99.99"}); apperror.CodeOf(err) != aggregateConflict {
				t.Fatalf("expected final aggregate of 100.00: %v", err)
			}
		})
	}
}
