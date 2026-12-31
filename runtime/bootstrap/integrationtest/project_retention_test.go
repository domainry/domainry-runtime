package integrationtest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	ormdriver "github.com/domainry/domainry-orm/driver"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
)

const contractModel = `{
 "schema_version":"1",
 "project":{"key":"agreements","name":"Agreements","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{
  "contract":{"name":"Contract","fields":{
    "subject":"text!;lifecycle_subject_identity;lifecycle_erase=retain","contact":"text;lifecycle_erase=delete"},
    "lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.contract.v1"}}},
  "notice":{"name":"Notice","fields":{
    "title":"text!","status":"select![active|deleted]=active","deleted_by":"text","deleted_at":"datetime"},
    "lifecycle_policy":{"mode":"soft_delete_only","retention":{"policy_key":"record.contract.v1"}}}
 },
 "roles":{"admin":{"name":"Admin","permissions":[]}}
}`

type retentionFixture struct {
	projectWriteFixture
	objects []definitionmodel.ObjectSchema
	store   *persistence.RuntimeStore
	repo    recordstore.RecordStore
	subject *recordapplication.RecordSubjectLifecycleApplicationService
}

func newRetentionFixture(t *testing.T) retentionFixture {
	t.Helper()
	app, objects, store := projectApplicationWithStore(t, contractModel, contractExtensions())
	writer := recordstore.NewRecordStore(store)
	f := projectWriteFixture{t, app, projectFieldActor(objects[0], "tenant-primary")}
	return retentionFixture{f, objects, store, writer, recordapplication.NewRecordSubjectLifecycleApplicationService(writer, objects, nil)}
}
func (f retentionFixture) object(key string) definitionmodel.ObjectSchema {
	f.t.Helper()
	for _, o := range f.objects {
		if o.Key == key {
			return o
		}
	}
	f.t.Fatal("missing object", key)
	return definitionmodel.ObjectSchema{}
}
func (f retentionFixture) asOwner(key string) projectWriteFixture {
	return projectWriteFixture{f.t, f.app, projectFieldActor(f.object(key), f.user.TenantID)}
}

func contractRow(who string) map[string]any {
	return map[string]any{"subject": who, "contact": "private"}
}

type retentionProbe struct {
	block  string
	intent string
	seen   time.Time
}

func (p *retentionProbe) CheckRecordDestruction(ctx context.Context, target lifecyclemodel.ResourceTarget, key, intent, actor string, anchor time.Time) (bool, error) {
	switch modulehost.ExecutorFromContext(ctx, nil).(type) {
	case *sql.Tx, ormdriver.Transaction:
	default:
		return false, errors.New("missing host transaction")
	}
	if target.TenantID != "tenant-primary" || target.Owner != "record" || target.ResourceID == "" || target.ResourceType == "" || actor == "" || key != "record.contract.v1" || anchor.IsZero() {
		return false, fmt.Errorf("invalid record scope: %+v %s %s", target, key, actor)
	}
	p.intent, p.seen = intent, anchor
	return target.ResourceID != p.block, nil
}

func requireRetentionDenied(t *testing.T, err error) {
	t.Helper()
	var conflict *mutation.PolicyConflictError
	code := apperror.CodeOf(err)
	if errors.As(err, &conflict) {
		code = conflict.Code
	}
	if code != "backend.policy.retention_guard" || strings.Contains(fmt.Sprint(err, apperror.ParamsOf(err)), "private") {
		t.Fatalf("expected generic retention rejection: %q %v %v %v", code, err, apperror.ParamsOf(err), errors.Unwrap(err))
	}
}

func TestProjectRetentionGuardedMutations(t *testing.T) {
	ctx := t.Context()
	f := newRetentionFixture(t)
	c, n := f.asOwner("contract"), f.asOwner("notice")
	id := c.create("contract", contractRow("a"))
	if err := f.app.Records.DeleteRecord(ctx, "contract", id, c.user); err == nil {
		t.Fatal("missing port allowed destruction")
	}
	p := &retentionProbe{block: id}
	if err := f.store.BindRecordRetention(p); err != nil {
		t.Fatal(err)
	}
	plans, err := f.app.Records.PlanDeleteMutation(ctx, "contract", id, "", c.user)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan %v", err)
	}
	copy := plans[0].CanonicalCommit()
	copy.Object.LifecyclePolicy.Retention.PolicyKey = "forged"
	del := plans[0].CanonicalCommit()
	if del.Object.LifecyclePolicy.Retention.PolicyKey != "record.contract.v1" {
		t.Fatal("mutable policy binding")
	}
	del.Record.CreatedAt = "1990-01-01T00:00:00Z"
	if err := f.repo.DeleteRecord(ctx, c.user.TenantID, del.Object, id); err == nil {
		t.Fatal("direct delete succeeded")
	}
	before := n.create("notice", map[string]any{"title": "before"})
	plan, _, err := f.app.Records.PlanUpdateMutation(ctx, "notice", before, map[string]any{"title": "after"}, n.user)
	if err != nil {
		t.Fatal(err)
	}
	requireRetentionDenied(t, f.repo.CommitRecordMutationBatch(ctx, c.user.TenantID, []transactionmodel.RecordMutationCommit{plan.CanonicalCommit(), del}))
	if p.intent != "hard_delete" || p.seen.Year() == 1990 {
		t.Fatalf("untrusted retention anchor: %+v", p)
	}
	n.expect("notice", before, "title", "before")
	c.expect("contract", id, "contact", "private")
	p.block = before
	err = f.app.Records.DeleteRecord(ctx, "notice", before, n.user)
	requireRetentionDenied(t, err)
	if p.intent != "soft_delete" {
		t.Fatal(p.intent)
	}
	n.expect("notice", before, "status", "active")
	p.block = ""
	if err := f.app.Records.DeleteRecord(ctx, "notice", before, n.user); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.Records.RestoreRecord(ctx, "notice", before, n.user); err != nil {
		t.Fatal(err)
	}
	n.expect("notice", before, "status", "active")
	for i := range 2 {
		replayed, err := f.app.Records.DeleteRecordExpectedIdempotent(ctx, "contract", id, "", "release", c.user)
		if err != nil || replayed != (i == 1) {
			t.Fatalf("replay %t %v", replayed, err)
		}
	}
	if len(c.rows("contract")) != 0 {
		t.Fatal("hard delete did not commit")
	}
}

func TestProjectRetentionProtectsErasureAfterPreparation(t *testing.T) {
	f := newRetentionFixture(t)
	ctx := t.Context()
	c := f.asOwner("contract")
	a, b := c.create("contract", contractRow("alice")), c.create("contract", contractRow("alice"))
	plan, err := f.subject.PrepareSubjectErasure(ctx, "request", c.user.TenantID, "alice")
	if err != nil {
		t.Fatal(err)
	}
	p := &retentionProbe{block: b}
	if err := f.store.BindRecordRetention(p); err != nil {
		t.Fatal(err)
	}
	erase := func() error {
		_, err := f.subject.ErasePreparedSubject(ctx, "request", c.user.TenantID, "alice", plan, nil)
		return err
	}
	requireRetentionDenied(t, erase())
	if p.intent != "erase" {
		t.Fatal(p.intent)
	}
	for _, id := range []string{a, b} {
		c.expect("contract", id, "contact", "private")
	}
	p.block = ""
	for range 2 {
		if err := erase(); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{a, b} {
		c.expect("contract", id, "contact", nil)
	}
}

func TestProjectRetentionRollsBackActionAndReferences(t *testing.T) {
	source := strings.Replace(nullableNoteModel(), `"name":"Customer"`, `"name":"Customer","lifecycle_policy":{"mode":"mutable","retention":{"policy_key":"record.contract.v1"}}`, 1)
	extensions := runtimeext.ProjectExtensions{BusinessHandlers: []runtimeext.BusinessHandler{closeCustomer{grant: runtimeext.ObjectCapabilityUpdate}}}
	app, objects, store := projectApplicationWithStore(t, source, extensions)
	f := projectWriterFixture(t, app, objects, extensions)
	id := f.create("customer", map[string]any{"name": "kept"})
	note := f.create("case_note", map[string]any{"customer": id, "reviewer": id})
	probe := &retentionProbe{block: id}
	if err := store.BindRecordRetention(probe); err != nil {
		t.Fatal(err)
	}
	invoke := func(key string) error {
		_, err := f.app.Actions.Invoke(t.Context(), actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "customer", ActionKey: "customer.close", RecordID: id, Principal: f.user, IdempotencyKey: key})
		return err
	}
	requireRetentionDenied(t, invoke("held"))
	if probe.intent != "hard_delete" {
		t.Fatal(probe.intent)
	}
	f.expect("customer", id, "name", "kept")
	f.expect("case_note", note, "customer", id)
	f.expect("case_note", note, "reviewer", id)
	probe.block = ""
	for range 2 {
		if err := invoke("approved"); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.rows("customer")) != 0 {
		t.Fatal("retained after release")
	}
	f.expect("case_note", note, "customer", nil)
	f.expect("case_note", note, "reviewer", nil)
}
