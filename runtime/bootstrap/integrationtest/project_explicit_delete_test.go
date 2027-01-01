package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

// A project must explicitly authorize and stage each child removal.
// Restrict still applies to every other live reference.
type removeCustomerNotes struct {
	grant bool
}

type noteRemoval struct {
	IDs []string `json:"ids"`
}

func (h removeCustomerNotes) Descriptor() runtimeext.HandlerDescriptor {
	d := closeCustomer{}.Descriptor()
	d.PayloadFields = runtimeext.TypedPayloadFields[noteRemoval]()
	if h.grant {
		d.ObjectCapabilities = append(d.ObjectCapabilities, runtimeext.ActionObjectCapability{ObjectKey: "case_note", Operations: []string{runtimeext.ObjectCapabilityDelete}})
	}
	return d
}

func (h removeCustomerNotes) Invoke(ctx context.Context, exec runtimeext.ActionExecution, raw json.RawMessage) (json.RawMessage, error) {
	var input noteRemoval
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, err
	}
	for _, id := range input.IDs {
		if _, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{ObjectKey: "case_note", Operation: runtimeext.MutationDelete, RecordID: id}); err != nil {
			return nil, err
		}
	}
	return closeCustomer{}.Invoke(ctx, exec, nil)
}

func TestProjectExplicitChildDeletesBeforeParent(t *testing.T) {
	for _, tc := range []struct {
		name  string
		count int
		grant bool
		want  string
	}{
		{"complete", 2, true, ""},
		{"partial", 1, true, "backend.relation.delete_restricted"},
		{"ungranted", 2, false, "backend.action.effect_authority_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := removeCustomerNotes{grant: tc.grant}
			var ids []string
			f := newProjectWriteFixture(t, noteDeleteModel(), h)
			id := f.create("customer", map[string]any{"name": "A"})
			for i := range 2 {
				item := f.create("case_note", map[string]any{"customer": id})
				if i < tc.count {
					ids = append(ids, item)
				}
			}
			_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "customer", ActionKey: "customer.close", RecordID: id, Principal: f.user, IdempotencyKey: "remove", Input: map[string]any{"ids": ids}})
			if (err != nil) != (tc.want != "") || err != nil && apperror.CodeOf(err) != tc.want {
				t.Fatalf("want %q, got %q: %v", tc.want, apperror.CodeOf(err), err)
			}
			parents, lines := len(f.rows("customer")), len(f.rows("case_note"))
			if err == nil && (parents != 0 || lines != 0) || err != nil && (parents != 1 || lines != 2) {
				t.Fatalf("partial write: parents=%d children=%d", parents, lines)
			}
		})
	}
}
