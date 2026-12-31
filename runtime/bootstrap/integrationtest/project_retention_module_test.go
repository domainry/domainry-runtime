package integrationtest

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	sdk "github.com/domainry/domainry-lifecycle-sdk"
	"github.com/domainry/domainry-lifecycle-sdk/access"
	"github.com/domainry/domainry-lifecycle-sdk/contract"
	model "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/lifecyclesdkfixture"
)

type retireContract struct{}

func (retireContract) Descriptor() runtimeext.HandlerDescriptor {
	return runtimeext.HandlerDescriptor{
		ActionKey: "contract.retire", ObjectKey: "contract", Kind: runtimeext.HandlerKindRecordOperation, HandlerRevision: "1",
		InputType: "example.com/legal.Input", OutputType: "example.com/legal.Output",
		ObjectCapabilities: []runtimeext.ActionObjectCapability{{ObjectKey: "contract", Operations: []string{runtimeext.ObjectCapabilityDelete}}},
	}
}

func (retireContract) Invoke(ctx context.Context, exec runtimeext.ActionExecution, _ json.RawMessage) (json.RawMessage, error) {
	_, err := exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationDelete, ObjectKey: "contract", RecordID: exec.Identity().RecordID})
	return json.RawMessage(`{}`), err
}

func contractExtensions() runtimeext.ProjectExtensions {
	return runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{retireContract{}}}
}

// The pinned module checks fail-closed admission until the owner port ships.
// The release gate additionally requires a real Lifecycle decision and audit.
func TestProjectRetentionModule(t *testing.T) {
	f := newRetentionFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	binding, err := lifecyclesdkfixture.Open(ctx, f.store, "retention")
	if err != nil {
		t.Fatal(err)
	}
	defer binding.Close(context.WithoutCancel(ctx))
	artifacts, err := binding.SubjectArtifacts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	owner := recordstore.LifecycleExecutor(f.store, binding.ArchiveStore(), f.objects...)
	if err := binding.BindOwners(ctx, sdk.OwnerExtensions{Executors: []contract.OwnerLifecycleExecutor{owner}, SubjectResolver: f.subject, SubjectHandlers: []contract.SubjectExecutionHandler{f.subject}, Artifacts: artifacts}); err != nil {
		t.Fatal(err)
	}
	c, n := f.asOwner("contract"), f.asOwner("notice")
	id := c.create("contract", contractRow("alice"))
	port, ok := binding.(persistence.RecordRetention)
	if !ok {
		if os.Getenv("RUNTIME_REQUIRE_RECORD_RETENTION") == "1" {
			t.Fatal("selected Lifecycle module has no retention port")
		}
		if err := f.app.Records.DeleteRecord(ctx, "contract", id, c.user); err == nil {
			t.Fatal("missing module port allowed deletion")
		}
		c.expect("contract", id, "contact", "private")
		t.Log("verified fail-closed behavior on the pinned module without the retention port")
		return
	}
	if err := f.store.BindRecordRetention(port); err != nil {
		t.Fatal(err)
	}
	tenant := c.user.TenantID
	writer := projectWriterFixture(t, f.app, f.objects, contractExtensions())
	invoke := func(ctx context.Context, key string) error {
		_, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "contract", ActionKey: "contract.retire", RecordID: id, Principal: writer.user, IdempotencyKey: key})
		return err
	}
	permissions := []string{sdk.ActionLifecyclePoliciesPublish, sdk.ActionLifecycleLegalHoldsCreate, sdk.ActionLifecycleLegalHoldsEnd}
	admin := access.Principal{Known: true, TenantID: tenant, UserID: "governor", Permissions: map[string]struct{}{}}
	for _, p := range permissions {
		admin.Permissions[p] = struct{}{}
	}
	identity := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: admin.UserID, TenantID: tenant, OrgID: "legal", RoleKey: "governor"}}, accessfixture.Bundle{Key: "governor", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")})
	adminCtx := identitysdk.WithRequestIdentity(ctx, identitysdk.RequestIdentity{Principal: identity.Principal})
	g := binding.Governance()
	const key = "record.contract.v1"
	publish := func(duration time.Duration, revision int64) model.PolicyVersion {
		t.Helper()
		v, err := g.PublishPolicy(adminCtx, model.PolicyVersion{Revision: revision, ApprovalRef: "approval", ChangePlanRef: "change", Policy: model.RetentionPolicy{Key: key, Version: "1", Owner: "record", Class: model.RetentionClassProduct, DefaultRetention: duration, MinimumRetention: duration, LegalHoldEligible: true, BackupBehavior: model.BackupBehaviorStandard, EraseBehavior: model.EraseBehaviorAnonymize}}, admin)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	hold := func(object, id string) string {
		t.Helper()
		now := time.Now().UTC()
		h, err := g.CreateLegalHold(adminCtx, model.LegalHold{TenantID: tenant, Owner: "record", ResourceType: object, ResourceID: id, Reason: "private legal review", Authority: "officer", AuditEvidence: "evidence", StartsAt: now.Add(-time.Hour), ReviewAt: now.Add(time.Hour)}, admin)
		if err != nil {
			t.Fatal(err)
		}
		return h.HoldID
	}
	end := func(id string) {
		t.Helper()
		if _, err := g.EndLegalHold(adminCtx, tenant, id, "officer", "approved", time.Now().UTC(), admin); err != nil {
			t.Fatal(err)
		}
	}
	publish(24*time.Hour, 1)
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "contract", id, c.user))
	policy := publish(time.Nanosecond, 2)
	plans, err := f.app.Records.PlanDeleteMutation(ctx, "contract", id, "", c.user)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan: %v", err)
	}
	raw, err := f.subject.PrepareSubjectErasure(ctx, "erase-a", tenant, "alice")
	if err != nil {
		t.Fatal(err)
	}
	h := hold("contract", id)
	requireRetentionDenied(t, f.repo.CommitRecordMutation(ctx, tenant, plans[0].CanonicalCommit()))
	requireRetentionDenied(t, invoke(ctx, "denied"))
	_, err = f.subject.ErasePreparedSubject(ctx, "erase-a", tenant, "alice", raw, nil)
	requireRetentionDenied(t, err)
	c.expect("contract", id, "contact", "private")
	if _, err = g.EndLegalHold(ctx, tenant, h, "officer", "forged", time.Now().UTC(), admin); err == nil {
		t.Fatal("release without grants")
	}
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "contract", id, c.user))
	end(h)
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
	h = hold("notice", notice)
	requireRetentionDenied(t, f.app.Records.DeleteRecord(ctx, "notice", notice, n.user))
	n.expect("notice", notice, "status", "active")
	end(h)
	if err := f.app.Records.DeleteRecord(ctx, "notice", notice, n.user); err != nil {
		t.Fatal(err)
	}
	// Simulate a worker with an empty, stale list. A later hold applies to the
	// business ID and must still protect the already soft-deleted record.
	h = hold("notice", notice)
	purge := func() model.CleanupBatchResult {
		t.Helper()
		now := time.Now().UTC().Add(time.Second)
		job := model.CleanupJob{TenantID: tenant, JobID: "cleanup", PolicyKey: key, Operation: model.OperationPurge, CreatedAt: now, UpdatedAt: now, RequestedBy: admin.UserID}
		res, err := owner.ProcessBatch(ctx, job, policy, nil, 10)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if x := purge(); x.Skipped != 1 || x.Purged != 0 || x.Archived != 0 {
		t.Fatalf("held cleanup %+v", x)
	}
	end(h)
	if x := purge(); x.Purged != 1 || x.Archived != 1 {
		t.Fatalf("released cleanup %+v", x)
	}
	if _, found, err := f.repo.GetRecord(ctx, tenant, f.object("notice"), notice); err != nil || found {
		t.Fatalf("purged=%t err=%v", !found, err)
	}
	q, args, err := query.NewTenantSelectBuilder(f.store.SQLRenderer, "_audit_events", tenant).Columns("record_id", "actor_id").Where(query.Equal("event", "lifecycle.record.destruction_authorized")).Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := f.store.DB().QueryContext(ctx, q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := map[string]int{}
	for rows.Next() {
		var row, actor string
		if err := rows.Scan(&row, &actor); err != nil {
			t.Fatal(err)
		}
		seen[row+"/"+actor]++
	}
	if rows.Err() != nil || len(seen) != 4 || seen[id+"/lifecycle"] != 1 || seen[id+"/"+writer.user.UserID] != 1 || seen[notice+"/"+n.user.UserID] != 1 || seen[notice+"/"+admin.UserID] != 1 {
		t.Fatalf("audit %v %v", seen, rows.Err())
	}
	t.Log("verified published policy, staged delete, Action rollback and replay, subject erasure, soft delete, independent release, archive, purge and four transactional decisions")
}
