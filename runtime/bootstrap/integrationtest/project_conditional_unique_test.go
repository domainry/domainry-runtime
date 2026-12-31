package integrationtest

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

const conditionalUniqueProject = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{
   "code":"text","region":"text!","status":"select![active|pending|closed|deleted]=active","deleted_at":"datetime","deleted_by":"text"},
   "lifecycle_policy":{"mode":"soft_delete_only"},
   "constraints":{"live_code":{"conditional_unique":{"fields":["region","code"],"condition_field":"status","condition_values":["pending","active"]}}}
 }},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestProjectConditionalUniqueAcrossStatusesAndRestore(t *testing.T) {
	ctx := t.Context()
	records, obj, first := projectFieldFixture(t, conditionalUniqueProject)
	create := func(actor principalmodel.Principal, region, code, status string) (recordmodel.Record, error) {
		return records.CreateRecord(ctx, obj.Key, map[string]any{"region": region, "code": code, "status": status}, actor)
	}
	checkConflict := func(err error) {
		t.Helper()
		if apperror.CodeOf(err) != "backend.unique.conditional" {
			t.Fatalf("want conditional conflict, got %q %v", apperror.CodeOf(err), err)
		}
	}
	if _, err := create(first, "east", "", "active"); err == nil {
		t.Fatal("missing active unique key accepted")
	}
	if _, err := create(first, "east", "", "closed"); err != nil {
		t.Fatal(err)
	}
	original, err := create(first, "east", "A", "active")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(first, "west", "A", "active"); err != nil {
		t.Fatal(err)
	}
	if _, err := create(projectFieldActor(obj, "tenant-other"), "east", "A", "active"); err != nil {
		t.Fatalf("different tenant: %v", err)
	}
	_, err = create(first, "east", "A", "pending")
	checkConflict(err)
	if err := records.DeleteRecord(ctx, obj.Key, original.RecordID, first); err != nil {
		t.Fatalf("delete: %v", err)
	}
	next, err := create(first, "east", "A", "pending")
	if err != nil {
		t.Fatalf("recreate after deletion: %v", err)
	}
	_, err = records.RestoreRecord(ctx, obj.Key, original.RecordID, first)
	checkConflict(err)
	if _, err := records.UpdateRecord(ctx, obj.Key, next.RecordID, map[string]any{"status": "closed"}, first); err != nil {
		t.Fatal(err)
	}
	restored, err := records.RestoreRecord(ctx, obj.Key, original.RecordID, first)
	if err != nil || restored.Data["status"] != "active" {
		t.Fatalf("restore: %v %v", restored.Data, err)
	}
	_, err = records.UpdateRecord(ctx, obj.Key, next.RecordID, map[string]any{"status": "pending"}, first)
	checkConflict(err)
}

func TestProjectConditionalUniqueConcurrentActivation(t *testing.T) {
	ctx := t.Context()
	records, obj, principal := projectFieldFixture(t, conditionalUniqueProject)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, status := range []string{"active", "pending"} {
		go func() {
			<-start
			_, err := records.CreateRecord(ctx, obj.Key, map[string]any{"region": "east", "code": "C", "status": status}, principal)
			results <- err
		}()
	}
	close(start)
	one, two := <-results, <-results
	if one != nil {
		one, two = two, one
	}
	if one != nil || two == nil {
		t.Fatalf("want one success, got %v, %v", one, two)
	}
	if apperror.CodeOf(two) != "backend.unique.conditional" && apperror.KindOf(two) != apperror.KindConflict {
		t.Fatalf("unexpected conflict %q %v", apperror.CodeOf(two), two)
	}
	page, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{}, principal)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("persisted purchases=%d err=%v", len(page.Items), err)
	}
}
