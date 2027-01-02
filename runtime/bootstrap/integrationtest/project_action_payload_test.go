package integrationtest

import (
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
)

type projectDecision struct {
	Approved bool `json:"approved"`
}

func TestProjectActionPayloadBeforeEffects(t *testing.T) {
	h := newGuardedAction()
	h.desc.PayloadFields = runtimeext.TypedPayloadFields[projectDecision]()
	f := newProjectWriteFixture(t, guardModel, h)
	for _, tc := range []struct {
		key, code, field string
		data             map[string]any
	}{
		{"wrong_type", "backend.validation.boolean", "approved", map[string]any{"approved": "true"}},
		{"extra", "backend.validation.unknown_field", "approval_token", map[string]any{"approved": true, "approval_token": "caller"}},
		{"implicit_revision", "backend.validation.unknown_field", "expected_version", map[string]any{"approved": true, "expected_version": 1}},
	} {
		t.Run(tc.key, func(t *testing.T) {
			id := f.create("item", map[string]any{"state": "ready", "size": 1, "capacity": 1})
			in := actionmodel.ActionInvocation{ObjectKey: "item", ActionKey: h.desc.ActionKey, RecordID: id,
				Principal: f.user, IdempotencyKey: tc.key, Input: tc.data}
			before := h.calls.Load()
			_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in)
			if apperror.CodeOf(err) != tc.code || apperror.ParamsOf(err)["field"] != tc.field || h.calls.Load() != before {
				t.Fatalf("wrong input reached handler or returned wrong error: calls=%d error=%v params=%v", h.calls.Load()-before, err, apperror.ParamsOf(err))
			}
			f.expect("item", id, "state", "ready")
			// A rejected input has not claimed the idempotency key.
			in.Input = map[string]any{"approved": false}
			if _, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, in); err != nil || h.calls.Load() != before+1 {
				t.Fatalf("valid declared field failed: %v", err)
			}
			f.expect("item", id, "state", "done")
		})
	}
}

func TestProjectActionPayloadDeclarations(t *testing.T) {
	model, err := projectmodel.Decode([]byte(guardModel))
	if err != nil {
		t.Fatal(err)
	}
	type field = definitionmodel.ActionPayloadField
	for _, tc := range []struct {
		name, path string
		configure  func(*runtimeext.HandlerDescriptor)
	}{
		{"nested_duplicate", "payload_fields/0/fields/1/key", func(d *runtimeext.HandlerDescriptor) {
			d.PayloadFields = []field{{Key: "items", Type: "object", Repeated: true, Fields: []field{{Key: "flag"}, {Key: "flag"}}}}
		}},
		{"reserved", "payload_fields/0/key", func(d *runtimeext.HandlerDescriptor) {
			d.PayloadFields = []field{{Key: "idempotency_key", Type: "text"}}
		}},
		{"unknown_default", "defaults/approval_id", func(d *runtimeext.HandlerDescriptor) {
			d.Defaults = map[string]any{"approval_id": "implicit"}
		}},
		{"bad_default_type", "payload_fields/0/default_value", func(d *runtimeext.HandlerDescriptor) {
			d.PayloadFields[0].DefaultValue = "true"
		}},
		{"token_default", "defaults/expected_version", func(d *runtimeext.HandlerDescriptor) {
			d.OptimisticConcurrency, d.ConcurrencyField = true, "size"
			d.Defaults = map[string]any{"expected_version": 1}
		}},
		{"wrong_token_type", "payload_fields/0/type", func(d *runtimeext.HandlerDescriptor) {
			d.OptimisticConcurrency, d.ConcurrencyField = true, "size"
			d.PayloadFields = []field{{Key: "expected_version", Type: "text"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newGuardedAction()
			h.desc.PayloadFields = runtimeext.TypedPayloadFields[projectDecision]()
			tc.configure(&h.desc)
			registry := runtimeext.NewProjectExtensionRegistry()
			if err := registry.RegisterProjectExtensions(runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{h}}); err != nil {
				t.Fatal(err)
			}
			registry.Freeze()
			err := projectvalidation.ValidateComposition(model, registry, nil)
			if err == nil || !strings.Contains(err.Error(), "/definitions/handlers/item.finish/"+tc.path) {
				t.Fatalf("expected %s, got %v", tc.path, err)
			}
		})
	}
}
