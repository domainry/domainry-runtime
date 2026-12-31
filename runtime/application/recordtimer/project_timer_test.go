package recordtimer

import (
	"context"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordtimermodel "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/model"
)

func TestProjectTimerChecksLeaseTwiceAndBindsEveryReference(t *testing.T) {
	tenant, err := principalmodel.NewTenantID("tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	timer := recordtimermodel.ProjectTimer{Tenant: tenant, ProjectKey: "sales", ObjectKey: "quote", RecordID: "quote-1",
		Grant: definitionmodel.RecordTimerCapability{Operation: definitionmodel.RecordTimerSchedule, Purpose: "expiry", TargetAction: "quote.fire"}}
	repo := &recordTimerRepositoryFake{}
	s := NewRecordTimerApplicationService(recordTimerTestSchema(), nil, repo)
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	s.worker.Clock = recordTimerFixedClock{now: now}
	due := now.Add(time.Second)
	change := recordtimermodel.Change{Timer: timer, DueAt: due.Add(time.Nanosecond), OperationID: "action-1"}
	commits, ref, err := s.PlanProjectChange(t.Context(), change)
	if err != nil || len(commits) != 1 || ref.Revision != 1 {
		t.Fatalf("new timer: %+v %v", ref, err)
	}
	row := commits[0].Record
	if row.Data["due_at"] != due.Add(time.Millisecond).Format(time.RFC3339Nano) {
		t.Fatal("rounded deadline down", row.Data["due_at"])
	}
	repo.get = func(context.Context, string, definitionmodel.ObjectSchema, string) (recordmodel.Record, bool, error) {
		return row, true, nil
	}
	alt, _ := principalmodel.NewTenantID("tenant-b")
	for _, mutate := range []func(*recordtimermodel.ProjectTimer){
		func(v *recordtimermodel.ProjectTimer) { v.ProjectKey = "other" },
		func(v *recordtimermodel.ProjectTimer) { v.RecordID = "quote-2" },
		func(v *recordtimermodel.ProjectTimer) { v.Tenant = alt },
		func(v *recordtimermodel.ProjectTimer) { v.Tenant = principalmodel.TenantID{} },
		func(v *recordtimermodel.ProjectTimer) { v.Grant.Purpose = "notice" },
		func(v *recordtimermodel.ProjectTimer) { v.Grant.TargetAction = "quote.other" },
	} {
		invalid := timer
		mutate(&invalid)
		invalid.Grant.Operation = definitionmodel.RecordTimerCancel
		if _, _, err := s.PlanProjectChange(t.Context(), recordtimermodel.Change{Timer: invalid, Expected: ref}); apperror.CodeOf(err) != "backend.record_timer.revision_conflict" {
			t.Fatalf("crossed scope %+v: %v", invalid, err)
		}
	}
	timer.Grant.Operation = definitionmodel.RecordTimerFire
	expires := due.Add(time.Minute)
	dispatch := recordtimermodel.Dispatch{TimerID: ref.TimerID, Owner: "worker-a", Token: 4}
	row.Data["status"], row.Data["lease_owner"], row.Data["fencing_token"] = "leased", dispatch.Owner, dispatch.Token
	row.Data["lease_expires_at"] = expires.Format(time.RFC3339Nano)
	s.worker.Clock = recordTimerFixedClock{now: expires.Add(-time.Nanosecond)}
	if got, err := s.ProjectDispatchDeadline(t.Context(), timer, dispatch); err != nil || !got.Equal(expires) {
		t.Fatalf("deadline: %s %v", got, err)
	}
	bad := dispatch
	bad.Owner = "another-worker"
	if _, err := s.PlanProjectCompletion(t.Context(), timer, bad); apperror.CodeOf(err) != "backend.record_timer.lease_lost" {
		t.Fatal(err)
	}
	finished, err := s.PlanProjectCompletion(t.Context(), timer, dispatch)
	if err != nil || len(finished) != 2 || finished[0].Conditions["lease_owner"] != dispatch.Owner || finished[0].Conditions["fencing_token"] != dispatch.Token || finished[0].Conditions["status"] != "leased" || finished[1].Record.Data["event_type"] != "succeeded" {
		t.Fatalf("completion missing fence: %+v %v", finished, err)
	}
	s.worker.Clock = recordTimerFixedClock{now: expires}
	if _, err := s.PlanProjectCompletion(t.Context(), timer, dispatch); apperror.CodeOf(err) != "backend.record_timer.lease_lost" || apperror.KindOf(err) != apperror.KindUnavailable {
		t.Fatalf("lease expiry was not retryable: %v", err)
	}
	if len(repo.committed) != 0 || row.Data["status"] != "leased" {
		t.Fatal("planning committed outside Action or mutated source")
	}
}
