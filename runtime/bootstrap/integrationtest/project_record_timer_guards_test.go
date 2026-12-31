package integrationtest

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/testsupport/quoteproject"
)

func timerCase(t *testing.T) (*quoteFixture, string, time.Time, runtimeext.RecordTimerReference) {
	t.Helper()
	f := openQuotes(t, filepath.Join(t.TempDir(), "quotes.db"), quoteproject.Extensions())
	id := f.create("quote", map[string]any{"status": "draft"})
	due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	return f, id, due, f.must(id, "set", due, runtimeext.RecordTimerReference{})
}

func (f *quoteFixture) events(ref runtimeext.RecordTimerReference, kind string, want int) {
	f.t.Helper()
	obj := recordtimerprojection.RecordTimerSystemObjects()[1]
	page, err := recordstore.NewRecordStore(f.db).ListRecords(f.t.Context(), f.user.TenantID, obj, recordmodel.RecordListQuery{
		Filters: map[string]any{"event_type": kind, "record_timer_id": ref.TimerID}, Pagination: recordmodel.OffsetPage(1, 50), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted,
		Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil || len(page.Items) != want {
		f.t.Fatalf("want %d %s events: got %d %v", want, kind, len(page.Items), err)
	}
}

func TestProjectRecordTimerRollbackAndRetry(t *testing.T) {
	f, id, due, ref := timerCase(t)
	fail := actionmodel.WithAcceptanceFailurePoint(t.Context(), actionmodel.AcceptanceFailureBeforeCommit)
	for _, tc := range []struct {
		key string
		at  time.Time
	}{{"withdraw", time.Time{}}, {"move", due.Add(time.Minute)}} {
		if _, err := f.invoke(fail, id, tc.key, tc.at, ref); apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
			t.Fatalf("injection %s: %v", tc.key, err)
		}
		f.timer(ref, "scheduled")
		f.expect("quote", id, "status", "open")
		f.expect("quote", id, "timer_ref", ref.TimerID)
	}
	next := f.must(id, "move", due.Add(time.Minute), ref)
	f.timer(ref, "superseded")
	due = due.Add(time.Minute)
	n, err := f.app.RecordTimers.ProcessDueRecordTimers(fail, f.user.TenantID, due, 1, timerWorkerScope())
	if n != 0 || apperror.CodeOf(err) != actionmodel.AcceptanceFailureInjectedCode {
		t.Fatalf("target injection: n=%d %v", n, err)
	}
	f.timer(next, "scheduled")
	f.expect("quote", id, "status", "open")
	f.events(next, "succeeded", 0)
	f.events(next, "retry_scheduled", 1)
	f.process(due.Add(4*time.Second), 0)
	f.process(due.Add(5*time.Second), 1)
	f.process(due.Add(time.Hour), 0)
	f.timer(next, "fired")
	f.events(next, "succeeded", 1)
	f.expect("quote", id, "status", "expired")
}

func TestProjectRecordTimerConcurrentCancelAndFire(t *testing.T) {
	f, id, due, ref := timerCase(t)
	start := make(chan struct{})
	cancelled := make(chan error, 1)
	type step struct {
		n   int
		err error
	}
	fired := make(chan step, 1)
	go func() { <-start; _, err := f.invoke(t.Context(), id, "withdraw", time.Time{}, ref); cancelled <- err }()
	go func() {
		<-start
		n, err := f.app.RecordTimers.ProcessDueRecordTimers(t.Context(), f.user.TenantID, due, 1, timerWorkerScope())
		fired <- step{n, err}
	}()
	close(start)
	err, result := <-cancelled, <-fired
	if result.err != nil {
		t.Fatalf("worker: %v cancellation: %v", result.err, err)
	}
	switch {
	case err == nil && result.n == 0:
		f.timer(ref, "cancelled")
		f.expect("quote", id, "status", "withdrawn")
		f.events(ref, "succeeded", 0)
	case apperror.CodeOf(err) == "backend.record_timer.revision_conflict" && result.n == 1:
		f.timer(ref, "fired")
		f.expect("quote", id, "status", "expired")
		f.events(ref, "succeeded", 1)
	default:
		t.Fatalf("cancel %v, fired %d", err, result.n)
	}
	f.process(due.Add(time.Hour), 0)
}

func TestProjectRecordTimerConcurrentReplacements(t *testing.T) {
	f, id, due, ref := timerCase(t)
	type outcome struct {
		ref runtimeext.RecordTimerReference
		err error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	for i := range 2 {
		go func() {
			<-start
			r, err := f.invoke(t.Context(), id, fmt.Sprint("move", i), due.Add(time.Duration(i+1)*time.Hour), ref)
			results <- outcome{r, err}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if a.err != nil {
		a, b = b, a
	}
	if a.err != nil || a.ref.Revision != 2 || apperror.CodeOf(b.err) != "backend.record_timer.revision_conflict" {
		t.Fatalf("replacements: %+v and %+v", a, b)
	}
	f.timer(ref, "superseded")
	f.timer(a.ref, "scheduled")
	f.expect("quote", id, "timer_ref", a.ref.TimerID)
	f.process(due, 0)
	f.process(due.Add(3*time.Hour), 1)
	f.events(a.ref, "succeeded", 1)
}

func (f *quoteFixture) claim(due time.Time) recordtimermodel.Lease {
	f.t.Helper()
	leases, err := f.app.RecordTimers.ClaimDueRecordTimers(f.t.Context(), f.user.TenantID, due, 1, timerWorkerScope())
	if err != nil || len(leases) != 1 {
		f.t.Fatalf("claim %d %v", len(leases), err)
	}
	return leases[0]
}

func (f *quoteFixture) dispatch(ctx context.Context, id string, lease recordtimermodel.Lease) error {
	actor := principalmodel.NewSystemPrincipal("record-timer:worker", timerWorkerScope(), "quote.fire")
	actor.TenantID = f.user.TenantID
	_, err := f.app.Actions.Invoke(ctx, actionmodel.ActionSourceRecordTimer, actionmodel.ActionInvocation{
		ObjectKey: "quote", RecordID: id, ActionKey: "quote.fire", Principal: actor, Actor: actor,
		TimerDispatch:  &recordtimermodel.Dispatch{TimerID: lease.Record.RecordID, Owner: lease.Owner, Token: lease.Token},
		IdempotencyKey: lease.Record.RecordID, PreventExecutionReclaim: true,
	})
	return err
}

func TestProjectRecordTimerStaleLeaseAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.db")
	f := openQuotes(t, path, quoteproject.Extensions())
	id := f.create("quote", map[string]any{"status": "draft"})
	due := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	ref := f.must(id, "set", due, runtimeext.RecordTimerReference{})
	old := f.claim(due)
	if _, err := f.invoke(t.Context(), id, "withdraw", time.Time{}, ref); apperror.CodeOf(err) != "backend.record_timer.revision_conflict" {
		t.Fatal(err)
	}
	f.close()
	f = openQuotes(t, path, quoteproject.Extensions())
	fresh := f.claim(due.Add(6 * time.Minute))
	if fresh.Token <= old.Token {
		t.Fatal("lease did not advance")
	}
	if err := f.dispatch(t.Context(), id, old); apperror.CodeOf(err) != "backend.record_timer.lease_lost" {
		t.Fatalf("old lease: %v", err)
	}
	f.expect("quote", id, "status", "open")
	f.timer(ref, "leased")
	f.events(ref, "succeeded", 0)
	if err := f.dispatch(t.Context(), id, fresh); err != nil {
		t.Fatalf("fresh lease: %v", err)
	}
	f.timer(ref, "fired")
	f.expect("quote", id, "status", "expired")
	f.events(ref, "succeeded", 1)
}

func TestProjectRecordTimerHonorsBusinessStateAtDeadline(t *testing.T) {
	f, id, due, ref := timerCase(t)
	if err := f.update("quote", id, map[string]any{"status": "withdrawn"}); err != nil {
		t.Fatal(err)
	}
	n, err := f.app.RecordTimers.ProcessDueRecordTimers(t.Context(), f.user.TenantID, due, 1, timerWorkerScope())
	if n != 0 || apperror.CodeOf(err) != "quote.not_open" {
		t.Fatalf("closed quote executed: n=%d %v", n, err)
	}
	f.expect("quote", id, "status", "withdrawn")
	f.events(ref, "succeeded", 0)
	f.timer(ref, "scheduled")
	f.must(id, "withdraw", time.Time{}, ref)
	f.process(due.Add(time.Hour), 0)
	f.timer(ref, "cancelled")
}
