package integrationtest

import (
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const bookingProject = `{
 "schema_version":"1",
 "project":{"key":"reservations","name":"Reservations","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"booking":{"name":"Booking","fields":{
   "building":"text!","room":"text!","start_at":"datetime!","end_at":"datetime!","status":"select![confirmed|cancelled|deleted]=confirmed"},
   "constraints":{"room_slot":{"temporal_exclusion":{"scope_fields":["building","room"],"start_field":"start_at","end_field":"end_at","status_field":"status","excluded_statuses":["cancelled","deleted"]}}}
 }},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func bookingSlot(building, room, start, end string) map[string]any {
	return map[string]any{"building": building, "room": room, "start_at": "2026-10-01T" + start, "end_at": "2026-10-01T" + end, "status": "confirmed"}
}

func TestProjectTemporalExclusionAcrossScopesAndStatuses(t *testing.T) {
	ctx := t.Context()
	records, obj, actor := projectFieldFixture(t, bookingProject)
	slot := func() map[string]any { return bookingSlot("east", "101", "09:00:00Z", "10:00:00Z") }
	create := func(data map[string]any) recordmodel.Record {
		t.Helper()
		row, err := records.CreateRecord(ctx, obj.Key, data, actor)
		if err != nil {
			t.Fatalf("create %v: %v", data, err)
		}
		return row
	}
	conflict := func(err error) {
		t.Helper()
		if apperror.CodeOf(err) != "backend.policy.temporal_exclusion" {
			t.Fatalf("expected temporal conflict: %v %v", err, apperror.ParamsOf(err))
		}
	}
	first := create(slot())
	adjacent := create(bookingSlot("east", "101", "10:00:00Z", "10:30:00Z"))
	for _, key := range []string{"building", "room"} {
		data := slot()
		data[key] = "other"
		create(data)
	}
	if _, err := records.CreateRecord(ctx, obj.Key, slot(), projectFieldActor(obj, "tenant-other")); err != nil {
		t.Fatal(err)
	}
	_, err := records.CreateRecord(ctx, obj.Key, bookingSlot("east", "101", "17:45:00+08:00", "18:00:00+08:00"), actor)
	conflict(err)
	other := projectFieldUser(obj, actor.TenantID, "user-2", "owner")
	if page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, other); err != nil || len(page.Items) != 0 {
		t.Fatalf("expected hidden records, got %d %v", len(page.Items), err)
	}
	_, err = records.CreateRecord(ctx, obj.Key, slot(), other)
	conflict(err)
	if strings.Contains(fmt.Sprint(apperror.ParamsOf(err), err), first.RecordID) {
		t.Fatalf("hidden booking exposed: %v", apperror.ParamsOf(err))
	}
	_, err = records.UpdateRecord(ctx, obj.Key, adjacent.RecordID, map[string]any{"start_at": "2026-10-01T09:59:59.999Z"}, actor)
	conflict(err)
	if _, err = records.UpdateRecord(ctx, obj.Key, first.RecordID, map[string]any{"status": "cancelled"}, actor); err != nil {
		t.Fatal(err)
	}
	create(slot())
	_, err = records.UpdateRecord(ctx, obj.Key, first.RecordID, map[string]any{"status": "confirmed"}, actor)
	conflict(err)
	for _, tc := range []struct{ start, end, status string }{
		{"10:00:00Z", "10:00:00Z", "confirmed"},
		{"11:00:00Z", "10:00:00Z", "cancelled"},
		{"10:00:00.0001Z", "10:00:00.0002Z", "confirmed"},
	} {
		data := bookingSlot("west", "102", tc.start, tc.end)
		data["status"] = tc.status
		if _, err := records.CreateRecord(ctx, obj.Key, data, actor); apperror.CodeOf(err) != "backend.policy.invalid_time_range" {
			t.Fatalf("invalid range %v: %v", data, err)
		}
	}
}

func TestProjectTemporalExclusionConcurrentEmptySlot(t *testing.T) {
	ctx := t.Context()
	records, obj, actor := projectFieldFixture(t, bookingProject)
	const writers = 8
	start := make(chan struct{})
	results := make(chan error, writers)
	for range writers {
		go func() {
			<-start
			_, err := records.CreateRecord(ctx, obj.Key, bookingSlot("east", "101", "09:00:00Z", "10:00:00Z"), actor)
			results <- err
		}()
	}
	close(start)
	successes := 0
	for range writers {
		if err := <-results; err == nil {
			successes++
		} else if apperror.CodeOf(err) != "backend.policy.temporal_exclusion" {
			t.Errorf("unexpected error %s %v", apperror.CodeOf(err), err)
		}
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, actor)
	if err != nil || len(page.Items) != 1 || successes != 1 {
		t.Fatalf("successes=%d persisted=%d err=%v", successes, len(page.Items), err)
	}
}
