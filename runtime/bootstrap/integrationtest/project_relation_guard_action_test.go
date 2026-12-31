package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type placePurchase struct{}
type placement struct {
	Disable bool `json:"disable"`
}

func (placePurchase) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ObjectKey: "supplier", ActionKey: "supplier.place", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/buying.Placement", OutputType: "example.com/buying.Receipt",
		PayloadFields: runtimeext.TypedPayloadFields[placement](),
		ObjectCapabilities: []runtimeext.ActionObjectCapability{
			{ObjectKey: "supplier", Operations: []string{runtimeext.ObjectCapabilityUpdate}},
			{ObjectKey: "purchase", Operations: []string{runtimeext.ObjectCapabilityCreate}},
		},
	}
}

func (placePurchase) Invoke(ctx context.Context, exec runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	var input placement
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	id := exec.Identity().RecordID
	work := []runtimeext.RecordMutation{
		{Operation: runtimeext.MutationUpdate, ObjectKey: "supplier", RecordID: id, Fields: map[string]any{"ceiling": "12"}},
		{Operation: runtimeext.MutationCreate, ObjectKey: "purchase", Fields: purchaseRow(id, "11")},
	}
	if input.Disable {
		work[0].Fields = map[string]any{"status": "disabled"}
		work[1].Fields = purchaseRow(id, "9")
		work[0], work[1] = work[1], work[0]
	}
	for _, m := range work {
		if _, err := exec.ApplyRecordMutation(ctx, m); err != nil {
			return nil, err
		}
	}
	return json.RawMessage(`{"ok":true}`), nil
}

func TestProjectRelationGuardAction(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject, placePurchase{})
	s := f.create("supplier", supplierFields("10"))
	invoke := func(disable bool, key string) (actionmodel.ActionInvocationResult, error) {
		return f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
			ObjectKey: "supplier", RecordID: s, ActionKey: "supplier.place", Principal: f.user, IdempotencyKey: key,
			Input: map[string]any{"disable": disable},
		})
	}
	_, err := invoke(true, "reject")
	requireGuardConflict(t, err)
	f.expect("supplier", s, "status", "approved")
	if len(f.rows("purchase")) != 0 {
		t.Fatal("uncommitted purchase escaped")
	}
	first, err := invoke(false, "raise")
	if err != nil {
		t.Fatalf("staged supplier: %v", err)
	}
	replay, err := invoke(false, "raise")
	if err != nil || first.InvocationID == "" || first.InvocationID != replay.InvocationID {
		t.Fatalf("replay %+v %v", replay, err)
	}
	f.expect("supplier", s, "ceiling", "12.00")
	if rows := f.rows("purchase"); len(rows) != 1 || rows[0].Data["amount"] != "11.000" {
		t.Fatalf("bad purchases %+v", rows)
	}
}

func TestProjectRelationGuardActionStagedParentRequiresRead(t *testing.T) {
	f := newProjectWriteFixture(t, supplierProject, placePurchase{})
	s := f.create("supplier", supplierFields("10"))
	_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: "supplier", RecordID: s, ActionKey: "supplier.place", Principal: guardActor(f.user.TenantID, "masked"), IdempotencyKey: "deny",
		Input: map[string]any{"disable": false},
	})
	if apperror.CodeOf(err) != recordmodel.RelatedUnavailableCode {
		t.Fatalf("expected concealed reference, got %q %v", apperror.CodeOf(err), err)
	}
	f.expect("supplier", s, "ceiling", "10.00")
	if len(f.rows("purchase")) != 0 {
		t.Fatal("unauthorized purchase")
	}
}
