package integrationtest

import (
	"context"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	model "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	"github.com/domainry/domainry-runtime/testsupport/contractproject"
	"github.com/domainry/domainry-runtime/testsupport/retentionfixture"
)

func contractExtensions() runtimeext.ProjectExtensions {
	return contractproject.Extensions()
}

// The pinned module checks fail-closed admission until the owner port ships.
// The release gate additionally requires a real Lifecycle decision and audit.
func TestProjectRetentionModule(t *testing.T) {
	f := newRetentionFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	module := retentionfixture.Bind(t, ctx, f.store, f.objects, f.subject, f.user.TenantID)
	c, n := f.asOwner("contract"), f.asOwner("notice")
	id := c.create("contract", contractRow("alice"))
	if module == nil {
		if err := f.app.Records.DeleteRecord(ctx, "contract", id, c.user); err == nil {
			t.Fatal("missing module port allowed deletion")
		}
		c.expect("contract", id, "contact", "private")
		t.Log("verified fail-closed behavior on the pinned module without the retention port")
		return
	}
	tenant := c.user.TenantID
	writer := projectWriterFixture(t, f.app, f.objects, contractExtensions())
	invoke := func(ctx context.Context, key string) error {
		_, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "contract", ActionKey: "contract.retire", RecordID: id, Principal: writer.user, IdempotencyKey: key})
		return err
	}
	const key = "record.contract.v1"
	module.Publish(t, ctx, key, 24*time.Hour, 1)
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "contract", id, c.user))
	policy := module.Publish(t, ctx, key, time.Nanosecond, 2)
	plans, err := f.app.Records.PlanDeleteMutation(ctx, "contract", id, "", c.user)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan: %v", err)
	}
	raw, err := f.subject.PrepareSubjectErasure(ctx, "erase-a", tenant, "alice")
	if err != nil {
		t.Fatal(err)
	}
	h := module.Hold(t, ctx, "contract", id)
	requireRetentionDenied(t, f.repo.CommitRecordMutation(ctx, tenant, plans[0].CanonicalCommit()))
	requireRetentionDenied(t, invoke(ctx, "denied"))
	_, err = f.subject.ErasePreparedSubject(ctx, "erase-a", tenant, "alice", raw, nil)
	requireRetentionDenied(t, err)
	c.expect("contract", id, "contact", "private")
	if _, err = module.Governance.EndLegalHold(ctx, tenant, h, "officer", "forged", time.Now().UTC(), module.Admin); err == nil {
		t.Fatal("release without grants")
	}
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "contract", id, c.user))
	module.Release(t, ctx, h)
	if _, err = f.subject.ErasePreparedSubject(ctx, "erase-a", tenant, "alice", raw, nil); err != nil {
		t.Fatal(err)
	}
	c.expect("contract", id, "contact", nil)
	// Authorization evidence must roll back with the Action. A successful
	// replay must not append another authorization event.
	fault := actionmodel.WithAcceptanceFailurePoint(ctx, actionmodel.AcceptanceFailureBeforeCommit)
	if err := invoke(fault, "approved"); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatalf("commit fault: %v", err)
	}
	c.expect("contract", id, "contact", nil)
	for range 2 {
		if err := invoke(ctx, "approved"); err != nil {
			t.Fatal(err)
		}
	}
	notice := n.create("notice", map[string]any{"title": "retained"})
	h = module.Hold(t, ctx, "notice", notice)
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "notice", notice, n.user))
	n.expect("notice", notice, "status", "active")
	module.Release(t, ctx, h)
	if err := f.app.Records.DeleteRecord(ctx, "notice", notice, n.user); err != nil {
		t.Fatal(err)
	}
	// Simulate a worker with an empty, stale list. A later hold applies to the
	// business ID and must still protect the already soft-deleted record.
	h = module.Hold(t, ctx, "notice", notice)
	purge := func() model.CleanupBatchResult {
		t.Helper()
		now := time.Now().UTC().Add(time.Second)
		job := model.CleanupJob{TenantID: tenant, JobID: "cleanup", PolicyKey: key, Operation: model.OperationPurge, CreatedAt: now, UpdatedAt: now, RequestedBy: module.Admin.UserID}
		res, err := module.Owner.ProcessBatch(ctx, job, policy, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if x := purge(); x.Skipped != 1 || x.Purged != 0 || x.Archived != 0 {
		t.Fatalf("held cleanup %+v", x)
	}
	module.Release(t, ctx, h)
	if x := purge(); x.Purged != 1 || x.Archived != 1 {
		t.Fatalf("released cleanup %+v", x)
	}
	if _, found, err := f.repo.GetRecord(ctx, tenant, f.object("notice"), notice); err != nil || found {
		t.Fatalf("purged=%t err=%v", !found, err)
	}
	seen := module.Decisions(t, ctx)
	if len(seen) != 4 || seen[id+"/lifecycle"] != 1 || seen[id+"/"+writer.user.UserID] != 1 || seen[notice+"/"+n.user.UserID] != 1 || seen[notice+"/"+module.Admin.UserID] != 1 {
		t.Fatalf("audit %v", seen)
	}
	t.Log("verified published policy, staged delete, Action rollback and replay, subject erasure, soft delete, independent release, archive, purge and four transactional decisions")
}
