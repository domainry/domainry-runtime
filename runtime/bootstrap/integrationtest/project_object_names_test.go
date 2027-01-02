package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

const projectObjectNames = `{
 "schema_version":"1",
 "project":{"key":"names","name":"Names","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
   "pipeline":{"name":"Source","fields":{"default_stage":"text"}},
   "pipeline_item":{"name":"Item","fields":{"current_stage":"text","version":"integer","last_transition_at":"text"}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`

func TestProjectObjectNamesDoNotSelectMutationRules(t *testing.T) {
	t.Run("create", func(t *testing.T) {
		f := newProjectWriteFixture(t, projectObjectNames)
		id := f.create("pipeline", map[string]any{"default_stage": "local"})
		f.expect("pipeline", id, "default_stage", "local")
		f.create("pipeline_item", map[string]any{"current_stage": "local"})
	})
	t.Run("update", func(t *testing.T) {
		f := newProjectWriteFixture(t, projectObjectNames)
		id := f.create("pipeline_item", map[string]any{"version": 7, "last_transition_at": "original"})
		if err := f.update("pipeline_item", id, map[string]any{"current_stage": "local", "expected_version": 6}); apperror.CodeOf(err) != "backend.record.version_conflict" {
			t.Fatalf("stale write = %v", err)
		}
		if err := f.update("pipeline_item", id, map[string]any{"current_stage": "local", "expected_version": 7}); err != nil {
			t.Fatal(err)
		}
		f.expect("pipeline_item", id, "current_stage", "local")
		f.expect("pipeline_item", id, "last_transition_at", "original")
		f.expect("pipeline_item", id, "version", int64(7))
	})
}

type namedProjectAction string

func (a namedProjectAction) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "pipeline_item." + string(a), ObjectKey: "pipeline_item", Kind: runtimeext.HandlerKindRecordOperation,
		InputType: "example.com/names.Input", OutputType: "example.com/names.Output", HandlerRevision: "1",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "pipeline_item", Operations: []string{runtimeext.ObjectCapabilityUpdate}}},
	}
}

func (a namedProjectAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationUpdate, ObjectKey: "pipeline_item", RecordID: exec.Identity().RecordID,
		Fields: map[string]any{"current_stage": string(a)},
	})
	return json.RawMessage(`{}`), err
}

func TestProjectOwnsNamedActions(t *testing.T) {
	f := newProjectWriteFixture(t, projectObjectNames, namedProjectAction("advance"), namedProjectAction("reopen"))
	id := f.create("pipeline_item", map[string]any{"version": 7})
	for _, key := range []string{"advance", "reopen"} {
		_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
			ObjectKey: "pipeline_item", RecordID: id, ActionKey: "pipeline_item." + key, Principal: f.user, IdempotencyKey: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		f.expect("pipeline_item", id, "current_stage", key)
		f.expect("pipeline_item", id, "version", int64(7))
	}
}
