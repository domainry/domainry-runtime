package integrationtest

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

type quoteFixture struct {
	projectWriteFixture
	db *persistence.RuntimeStore
}

func openQuotes(t *testing.T, path string, ext runtimeext.ProjectExtensions) *quoteFixture {
	t.Helper()
	model, err := projectmodel.Decode([]byte(quoteproject.Model))
	if err != nil {
		t.Fatal(err)
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(ext); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	store, err := persistence.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	f := &quoteFixture{db: store}
	t.Cleanup(f.close)
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	objects := append(compiled.Objects, recordtimerprojection.RecordTimerSystemObjects()...)
	services := runtimetestkit.NewRuntimeServices(ctx, runtimetestkit.RuntimeServicesConfig{ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: objects, ProjectExtensions: registry, Store: store})
	app := services.Applications()
	if errs := app.Actions.CatalogValidationErrors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	f.projectWriteFixture = projectWriterFixture(t, app, compiled.Objects, ext)
	return f
}

func (f *quoteFixture) close() {
	if f.db != nil {
		_ = f.db.Close()
		f.db = nil
	}
}

func (f *quoteFixture) invoke(ctx context.Context, id, key string, due time.Time, ref runtimeext.RecordTimerReference) (runtimeext.RecordTimerReference, error) {
	op := "quote.cancel"
	input := map[string]any{"timer_id": ref.TimerID, "revision": ref.Revision}
	if !due.IsZero() {
		op = "quote.schedule"
		input["due"] = due.UTC().Format(time.RFC3339Nano)
	}
	result, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceHTTP, actionmodel.ActionInvocation{ObjectKey: "quote", RecordID: id, ActionKey: op, IdempotencyKey: key, Principal: f.user, Input: input})
	if err != nil {
		return runtimeext.RecordTimerReference{}, err
	}
	b, _ := json.Marshal(result.Output["data"])
	var got runtimeext.RecordTimerReference
	if err := json.Unmarshal(b, &got); err != nil || got.TimerID == "" {
		return got, fmt.Errorf("invalid quote result %+v: %v", result, err)
	}
	return got, nil
}
func (f *quoteFixture) must(id, key string, due time.Time, ref runtimeext.RecordTimerReference) runtimeext.RecordTimerReference {
	f.t.Helper()
	got, err := f.invoke(f.t.Context(), id, key, due, ref)
	if err != nil {
		f.t.Fatalf("%s: %s %v %+v", key, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	return got
}

func (f *quoteFixture) timer(ref runtimeext.RecordTimerReference, status string) recordmodel.Record {
	f.t.Helper()
	row, found, err := recordstore.NewRecordStore(f.db).GetRecord(f.t.Context(), f.user.TenantID, recordtimerprojection.RecordTimerSystemObjects()[0], ref.TimerID)
	if err != nil || !found || row.Data["status"] != status {
		f.t.Fatalf("want %s got %v %+v %v", status, found, row, err)
	}
	return row
}
func timerWorkerScope() principalmodel.SystemScope {
	return principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "process quote expirations")
}
func (f *quoteFixture) process(now time.Time, n int) {
	f.t.Helper()
	got, err := f.app.RecordTimers.ProcessDueRecordTimers(f.t.Context(), f.user.TenantID, now, 10, timerWorkerScope())
	if err != nil || got != n {
		f.t.Fatalf("expected %d completed, got %d %s %v %+v", n, got, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
}
func TestProjectRecordTimerRescheduleAndRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.db")
	f := openQuotes(t, path, quoteproject.Extensions())
	id := f.create("quote", map[string]any{"status": "draft"})
	due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	first := f.must(id, "set", due, runtimeext.RecordTimerReference{})
	if first.Revision != 1 || f.must(id, "set", due, runtimeext.RecordTimerReference{}) != first {
		t.Fatal("schedule was not idempotent")
	}
	f.timer(first, "scheduled")
	second := f.must(id, "move", due.Add(time.Hour), first)
	if second.Revision != 2 || first.TimerID == second.TimerID || f.must(id, "move", due.Add(time.Hour), first) != second {
		t.Fatal("did not advance exactly once")
	}
	f.timer(first, "superseded")
	if row := f.timer(second, "scheduled"); row.Data["supersedes_timer_id"] != first.TimerID {
		t.Fatal(row)
	}
	f.expect("quote", id, "timer_ref", second.TimerID)
	f.process(due, 0)
	f.expect("quote", id, "status", "open")
	f.close()
	f = openQuotes(t, path, quoteproject.Extensions())
	f.process(due.Add(time.Hour), 1)
	f.timer(second, "fired")
	f.expect("quote", id, "status", "expired")
	f.process(due.Add(2*time.Hour), 0)
	if _, err := f.invoke(t.Context(), id, "late", time.Time{}, second); apperror.CodeOf(err) != "backend.record_timer.revision_conflict" {
		t.Fatalf("late cancellation: %v", err)
	}
}

func TestProjectRecordTimerCancelAndRecreate(t *testing.T) {
	f := openQuotes(t, filepath.Join(t.TempDir(), "quotes.db"), quoteproject.Extensions())
	id := f.create("quote", map[string]any{"status": "draft"})
	other := f.create("quote", map[string]any{"status": "draft"})
	due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	zero := runtimeext.RecordTimerReference{}
	first := f.must(id, "set", due, zero)
	wrong := first
	wrong.Revision++
	for _, tc := range []struct {
		key, id string
		due     time.Time
		ref     runtimeext.RecordTimerReference
	}{
		{"duplicate", id, due, zero}, {"other", other, time.Time{}, first}, {"stale", id, due, wrong}, {"missing", id, time.Time{}, zero},
	} {
		want := "backend.record_timer.revision_conflict"
		if tc.key == "missing" {
			want = "backend.validation.required"
		}
		if _, err := f.invoke(t.Context(), tc.id, tc.key, tc.due, tc.ref); apperror.CodeOf(err) != want {
			t.Fatalf("%s: %v", tc.key, err)
		}
		f.timer(first, "scheduled")
	}
	if f.must(id, "cancel", time.Time{}, first) != first {
		t.Fatal("wrong cancelled revision")
	}
	f.expect("quote", id, "status", "withdrawn")
	f.timer(first, "cancelled")
	next := f.must(id, "new", due.Add(time.Hour), zero)
	if first.TimerID == next.TimerID || next.Revision != 1 {
		t.Fatal("cancelled revision reused")
	}
	if _, err := f.invoke(t.Context(), id, "stale-cancel", time.Time{}, first); apperror.CodeOf(err) != "backend.record_timer.revision_conflict" {
		t.Fatal(err)
	}
	if f.must(id, "cancel", time.Time{}, first) != first {
		t.Fatal("cancellation did not replay")
	}
	f.process(due, 0)
	f.timer(next, "scheduled")
	f.process(due.Add(time.Hour), 1)
	f.expect("quote", id, "status", "expired")
	f.expect("quote", other, "status", "draft")
}
