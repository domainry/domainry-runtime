package integrationtest

import (
	"context"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/testsupport/lifecyclesdkfixture"
)

const cleanupPolicyProject = `{
 "schema_version":"1",
 "project":{"key":"cleanup","name":"Cleanup","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
   "source_event":{"name":"Source event","fields":{"status":"select![active|deleted]=active","deleted_at":"datetime","deleted_by":"text"}},
   "entry":{"name":"Entry","lifecycle_policy":{"mode":"soft_delete_only","restore_status":"ready"},
     "fields":{"status":"select![ready|deleted]=ready","deleted_at":"datetime","deleted_by":"text"}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
}`

func TestProjectCleanupRequiresExplicitSoftDelete(t *testing.T) {
	ctx := t.Context()
	ext := runtimeext.ProjectExtensions{}
	app, objects, store := projectApplicationWithStore(t, cleanupPolicyProject, ext)
	f := projectWriterFixture(t, app, objects, ext)
	// A source system can report a deletion without deleting the local event.
	event := f.create("source_event", map[string]any{
		"status": "deleted", "deleted_by": "source", "deleted_at": "2020-01-01T00:00:00Z",
	})
	entry := f.create("entry", map[string]any{})
	plans, err := app.Records.PlanDeleteMutation(ctx, "source_event", event, "", f.user)
	if err != nil || len(plans) != 1 || plans[0].CanonicalCommit().Operation != "delete" {
		t.Fatalf("ordinary event should plan a normal delete: plans=%d err=%v", len(plans), err)
	}
	binding, err := lifecyclesdkfixture.Open(ctx, store, "cleanup")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(context.WithoutCancel(ctx)) })
	owner := recordstore.LifecycleExecutor(store, binding.ArchiveStore(), objects...)
	policy := lifecyclemodel.PolicyVersion{Policy: lifecyclemodel.RetentionPolicy{
		Key: "record.object.default.v1", Owner: "record", DefaultRetention: time.Hour,
	}}
	check := func(want int64) {
		t.Helper()
		now := time.Now().UTC().Add(2 * time.Hour)
		previewCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		preview, err := owner.Preview(previewCtx, f.user.TenantID, policy, now)
		if err != nil || preview.Rows != want {
			t.Errorf("cleanup preview: want %d, got %+v err=%v", want, preview, err)
		}
		job := lifecyclemodel.CleanupJob{
			TenantID: f.user.TenantID, PolicyKey: policy.Policy.Key, CreatedAt: now, UpdatedAt: now,
			Operation: lifecyclemodel.OperationPurge, DryRun: true,
		}
		batch, err := owner.ProcessBatch(ctx, job, policy, nil, 10)
		if err != nil || batch.Scanned != want || !batch.Done || batch.Purged != 0 || batch.Archived != 0 {
			t.Errorf("dry run: want %d, got %+v err=%v", want, batch, err)
		}
	}
	store.DB().SetMaxOpenConns(1)
	check(0)
	if err := app.Records.DeleteRecord(ctx, "entry", entry, f.user); err != nil {
		t.Fatal(err)
	}
	check(1)
	if _, err := app.Records.RestoreRecord(ctx, "entry", entry, f.user); err != nil {
		t.Fatal(err)
	}
	check(0)
	f.expect("entry", entry, "status", "ready")
	if _, err := app.Records.RestoreRecord(ctx, "source_event", event, f.user); apperror.CodeOf(err) != "backend.record.restore_unsupported" {
		t.Errorf("restore of an ordinary event: %v", err)
	}
	f.expect("source_event", event, "deleted_by", "source")
}

// Restore at the archive boundary to reproduce a change after candidate selection.
type restoreDuringCleanup struct {
	lifecyclecontract.ArchiveStore
	beforeRead, afterArchive func() error
}

func (a restoreDuringCleanup) Archived(ctx context.Context, tenant, table, id, policy string) (bool, error) {
	if a.beforeRead != nil {
		if err := a.beforeRead(); err != nil {
			return false, err
		}
	}
	return a.ArchiveStore.Archived(ctx, tenant, table, id, policy)
}

func (a restoreDuringCleanup) ArchivePayload(ctx context.Context, owner string, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, table, id string, payload []byte) (bool, error) {
	created, err := a.ArchiveStore.ArchivePayload(ctx, owner, job, policy, table, id, payload)
	if err == nil && created && a.afterArchive != nil {
		err = a.afterArchive()
	}
	return created, err
}

func TestProjectCleanupRechecksRestoredRecord(t *testing.T) {
	for _, stage := range []string{"before read", "after archive", "unchanged"} {
		t.Run(stage, func(t *testing.T) { testCleanupDuringRestore(t, stage) })
	}
}

func testCleanupDuringRestore(t *testing.T, stage string) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ext := runtimeext.ProjectExtensions{}
	app, objects, store := projectApplicationWithStore(t, cleanupPolicyProject, ext)
	f := projectWriterFixture(t, app, objects, ext)
	binding, err := lifecyclesdkfixture.Open(ctx, store, "changed")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(context.WithoutCancel(ctx)) })
	id := f.create("entry", map[string]any{})
	if err := app.Records.DeleteRecord(ctx, "entry", id, f.user); err != nil {
		t.Fatal(err)
	}
	policy := lifecyclemodel.PolicyVersion{Policy: lifecyclemodel.RetentionPolicy{
		Key: "record.object.default.v1", Owner: "record", DefaultRetention: time.Hour, Version: "1",
	}}
	now := time.Now().UTC().Add(2 * time.Hour)
	restore := func() error {
		_, err := app.Records.RestoreRecord(ctx, "entry", id, f.user)
		return err
	}
	archives := restoreDuringCleanup{ArchiveStore: binding.ArchiveStore()}
	var wantArchived, wantPurged, wantSkipped int64
	switch stage {
	case "before read":
		archives.beforeRead, wantSkipped = restore, 1
	case "after archive":
		archives.afterArchive, wantArchived, wantSkipped = restore, 1, 1
	case "unchanged":
		wantArchived, wantPurged = 1, 1
	}
	owner := recordstore.LifecycleExecutor(store, archives, objects...)
	job := lifecyclemodel.CleanupJob{
		TenantID: f.user.TenantID, JobID: "restore-test", PolicyKey: policy.Policy.Key, CreatedAt: now, UpdatedAt: now,
		RequestedBy: f.user.UserID, Operation: lifecyclemodel.OperationPurge,
	}
	batch, err := owner.ProcessBatch(ctx, job, policy, nil, 10)
	if err != nil || batch.Scanned != 1 || batch.Skipped != wantSkipped || batch.Purged != wantPurged || batch.Archived != wantArchived || !batch.Done {
		t.Errorf("purge result: %+v err=%v", batch, err)
	}
	if wantPurged == 0 {
		f.expect("entry", id, "status", "ready")
	}
}
