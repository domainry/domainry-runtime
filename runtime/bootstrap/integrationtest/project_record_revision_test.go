package integrationtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

const revisionProject = `{
 "schema_version":"1",
 "project":{"key":"revisions","name":"Revisions","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
   "document":{"name":"Document","fields":{"version":"text!","revision":"integer!","title":"text"}},
   "note":{"name":"Note","fields":{"revision":"integer!","title":"text"}},
   "draft":{"name":"Draft","lifecycle_policy":{"mode":"soft_delete_only"},
     "fields":{"version":"text!","revision":"integer!","status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`

func TestProjectLifecyclePreservesBusinessVersion(t *testing.T) {
	f := newProjectWriteFixture(t, revisionProject)
	ctx := t.Context()
	id := f.create("draft", map[string]any{"version": "edition-A", "revision": 7})
	plans, err := f.app.Records.PlanDeleteMutation(ctx, "draft", id, "", f.user)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan delete: %d plans, err=%v", len(plans), err)
	}
	if deleted := plans[0].CanonicalCommit().Record; !deleted.Deleted || deleted.Data["version"] != "edition-A" {
		t.Errorf("delete changed business version: %+v", deleted.Data)
	}
	if err := f.app.Records.DeleteRecord(ctx, "draft", id, f.user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.Records.RestoreRecord(ctx, "draft", id, f.user); err != nil {
		t.Fatal(err)
	}
	f.expect("draft", id, "version", "edition-A")
}

type revisionAction struct {
	object    string
	operation runtimeext.MutationOperation
}

func (a revisionAction) Descriptor() runtimeext.HandlerDescriptor {
	name := map[runtimeext.MutationOperation]string{
		runtimeext.MutationUpdate: "edit", runtimeext.MutationDelete: "remove", runtimeext.MutationRestore: "reopen",
	}[a.operation]
	return runtimeext.HandlerDescriptor{
		ActionKey: a.object + "." + name, ObjectKey: a.object, Kind: runtimeext.HandlerKindRecordOperation,
		InputType: "example.com/revisions.Input", OutputType: "example.com/revisions.Output", HandlerRevision: "1",
		OptimisticConcurrency: true, ConcurrencyField: "revision",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: a.object, Operations: []string{string(a.operation)}}},
	}
}

func (a revisionAction) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	// Only the host receives the caller's token. The project owns the write.
	change := runtimeext.RecordMutation{ObjectKey: a.object, RecordID: exec.Identity().RecordID, Operation: a.operation}
	if a.operation == runtimeext.MutationUpdate {
		change.Fields = map[string]any{"title": "edited", "revision": 8}
	}
	_, err := exec.ApplyRecordMutation(ctx, change)
	return json.RawMessage(`{}`), err
}

func (a revisionAction) run(f projectWriteFixture, id, key string, token any) error {
	_, err := f.app.Actions.Invoke(f.t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{
		ObjectKey: a.object, RecordID: id, ActionKey: a.Descriptor().ActionKey, Principal: f.user, IdempotencyKey: key,
		Input: map[string]any{"expected_version": token},
	})
	return err
}

func TestProjectSoftDeleteAndRestoreCheckDeclaredRevision(t *testing.T) {
	remove, restore := revisionAction{"draft", runtimeext.MutationDelete}, revisionAction{"draft", runtimeext.MutationRestore}
	f := newProjectWriteFixture(t, revisionProject, remove, restore)
	id := f.create("draft", map[string]any{"version": "6", "revision": 7})
	if err := remove.run(f, id, "stale-remove", 6); apperror.CodeOf(err) != "backend.record.version_conflict" {
		t.Fatalf("stale soft delete: %v", err)
	}
	f.expect("draft", id, "status", "active")
	if err := remove.run(f, id, "remove", 7); err != nil {
		t.Fatal(err)
	}
	if err := restore.run(f, id, "stale-restore", 6); apperror.CodeOf(err) != "backend.record.version_conflict" {
		t.Fatalf("stale restore: %v", err)
	}
	if err := restore.run(f, id, "restore", 7); err != nil {
		t.Fatal(err)
	}
	f.expect("draft", id, "status", "active")
	f.expect("draft", id, "version", "6")
	f.expect("draft", id, "revision", int64(7))
}

func TestProjectConcurrentRevisionWriters(t *testing.T) {
	a := revisionAction{"document", runtimeext.MutationUpdate}
	f := newProjectWriteFixture(t, revisionProject, a)
	id := f.create("document", map[string]any{"revision": 7, "version": "edition-A", "title": "original"})
	type result struct {
		key string
		err error
	}
	start, results := make(chan struct{}), make(chan result, 2)
	for _, key := range []string{"first", "second"} {
		go func() {
			<-start
			results <- result{key, a.run(f, id, key, 7)}
		}()
	}
	close(start)
	winner, loser := <-results, <-results
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || apperror.CodeOf(loser.err) != "backend.record.version_conflict" {
		t.Fatalf("want one commit and one conflict, got %v and %v", winner.err, loser.err)
	}
	if err := a.run(f, id, winner.key, 7); err != nil {
		t.Fatalf("successful request lost its receipt: %v", err)
	}
	f.expect("document", id, "revision", int64(8))
	f.expect("document", id, "version", "edition-A")
}

func TestProjectActionUsesDeclaredRevision(t *testing.T) {
	for _, a := range []revisionAction{{"note", runtimeext.MutationUpdate}, {"document", runtimeext.MutationUpdate}, {"document", runtimeext.MutationDelete}} {
		t.Run(a.Descriptor().ActionKey, func(t *testing.T) {
			f := newProjectWriteFixture(t, revisionProject, a)
			data := map[string]any{"revision": 7, "title": "original"}
			if a.object == "document" {
				// The stale token matches the wrong column.
				data["version"] = "6"
			}
			id := f.create(a.object, data)
			if err := a.run(f, id, "stale", 6); apperror.CodeOf(err) != "backend.record.version_conflict" {
				t.Errorf("stale write: %v", err)
			}
			f.expect(a.object, id, "title", "original")
			if err := a.run(f, id, "valid", 7); err != nil {
				t.Fatal(err)
			}
			if a.operation == runtimeext.MutationDelete {
				if len(f.rows(a.object)) != 0 {
					t.Fatal("record was not removed")
				}
				return
			}
			f.expect(a.object, id, "title", "edited")
			f.expect(a.object, id, "revision", int64(8))
			if a.object == "document" {
				f.expect(a.object, id, "version", "6")
			}
			if err := a.run(f, id, "reused", 7); apperror.CodeOf(err) != "backend.record.version_conflict" {
				t.Errorf("old token after successful update: %v", err)
			}
		})
	}
}
