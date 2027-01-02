// Package retentionfixture binds the selected Lifecycle module to the same
// SQLite store as the project. Only the governor can publish or release holds.
package retentionfixture

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	sdk "github.com/domainry/domainry-lifecycle-sdk"
	"github.com/domainry/domainry-lifecycle-sdk/access"
	"github.com/domainry/domainry-lifecycle-sdk/contract"
	model "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-orm/query"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
	"github.com/domainry/domainry-runtime/testsupport/lifecyclesdkfixture"
)

type Module struct {
	Owner      contract.OwnerLifecycleExecutor
	Admin      access.Principal
	Governance sdk.Governance
	identity   identitysdk.RequestIdentity
	store      *persistence.RuntimeStore
}

// Bind returns nil only when the selected module lacks the transactional
// port. The strict module gate rejects that case before any assertions run.
func Bind(t testing.TB, ctx context.Context, store *persistence.RuntimeStore, objects []definitionmodel.ObjectSchema, subject *recordapplication.RecordSubjectLifecycleApplicationService, tenant string) *Module {
	t.Helper()
	binding, err := lifecyclesdkfixture.Open(ctx, store, "retention")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(context.WithoutCancel(ctx)) })
	artifacts, err := binding.SubjectArtifacts(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	owner := recordstore.LifecycleExecutor(store, binding.ArchiveStore(), objects...)
	if err := binding.BindOwners(ctx, sdk.OwnerExtensions{Executors: []contract.OwnerLifecycleExecutor{owner}, SubjectResolver: subject, SubjectHandlers: []contract.SubjectExecutionHandler{subject}, Artifacts: artifacts}); err != nil {
		t.Fatal(err)
	}
	port, ok := binding.(persistence.RecordRetention)
	if !ok {
		if os.Getenv("RUNTIME_REQUIRE_RECORD_RETENTION") == "1" {
			t.Fatal("selected Lifecycle module has no retention port")
		}
		return nil
	}
	if err := store.BindRecordRetention(port); err != nil {
		t.Fatal(err)
	}
	module := ForHost(store, binding, tenant)
	module.Owner = owner
	return module
}

// ForHost operates on an existing host binding without reopening Lifecycle
// or replacing the host's retention port.
func ForHost(store *persistence.RuntimeStore, binding sdk.Binding, tenant string) *Module {
	permissions := []string{sdk.ActionLifecyclePoliciesPublish, sdk.ActionLifecycleLegalHoldsCreate, sdk.ActionLifecycleLegalHoldsEnd}
	admin := access.Principal{Known: true, TenantID: tenant, UserID: "governor", Permissions: map[string]struct{}{}}
	for _, p := range permissions {
		admin.Permissions[p] = struct{}{}
	}
	identity := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: admin.UserID, TenantID: tenant, OrgID: "legal", RoleKey: "governor"}}, accessfixture.Bundle{Key: "governor", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, "all")})
	return &Module{Admin: admin, Governance: binding.Governance(), identity: identitysdk.RequestIdentity{Principal: identity.Principal}, store: store}
}

func (m *Module) Publish(t testing.TB, ctx context.Context, key string, duration time.Duration, revision int64) model.PolicyVersion {
	t.Helper()
	policy := model.RetentionPolicy{
		Key: key, Version: "1", Owner: "record", Class: model.RetentionClassProduct,
		DefaultRetention: duration, MinimumRetention: duration, LegalHoldEligible: true,
		BackupBehavior: model.BackupBehaviorStandard, EraseBehavior: model.EraseBehaviorAnonymize,
	}
	v, err := m.Governance.PublishPolicy(identitysdk.WithRequestIdentity(ctx, m.identity), model.PolicyVersion{
		Revision: revision, ApprovalRef: "approval", ChangePlanRef: "change", Policy: policy,
	}, m.Admin)
	if err != nil {
		// The SDK exposes a stable error code. Keep the driver's extended
		// code for CI diagnosis without logging the policy or SQL arguments.
		var driverError interface{ Code() int }
		if errors.As(err, &driverError) {
			t.Fatalf("publish retention policy revision %d: %v (%s code %d)", revision, err, m.store.Driver(), driverError.Code())
		}
		t.Fatalf("publish retention policy revision %d: %v (cause %T)", revision, err, errors.Unwrap(err))
	}
	return v
}

func (m *Module) Hold(t testing.TB, ctx context.Context, object, id string) string {
	t.Helper()
	now := time.Now().UTC()
	h, err := m.Governance.CreateLegalHold(identitysdk.WithRequestIdentity(ctx, m.identity), model.LegalHold{
		TenantID: m.Admin.TenantID, Owner: "record", ResourceType: object, ResourceID: id,
		Reason: "private legal review", Authority: "officer", AuditEvidence: "evidence",
		StartsAt: now.Add(-time.Hour), ReviewAt: now.Add(time.Hour),
	}, m.Admin)
	if err != nil || h.HoldID == "" {
		t.Fatalf("create hold on %s: missing hold ID or error: %v", object, err)
	}
	return h.HoldID
}

func (m *Module) Release(t testing.TB, ctx context.Context, id string) {
	t.Helper()
	if _, err := m.Governance.EndLegalHold(identitysdk.WithRequestIdentity(ctx, m.identity), m.Admin.TenantID, id, "officer", "approved", time.Now().UTC(), m.Admin); err != nil {
		t.Fatal(err)
	}
}

func (m *Module) Decisions(t testing.TB, ctx context.Context) map[string]int {
	t.Helper()
	q, args, err := query.NewTenantSelectBuilder(m.store.SQLRenderer, "_audit_events", m.Admin.TenantID).Columns("record_id", "actor_id").Where(query.Equal("event", "lifecycle.record.destruction_authorized")).Build()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := m.store.DB().QueryContext(ctx, q, args...)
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
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return seen
}
