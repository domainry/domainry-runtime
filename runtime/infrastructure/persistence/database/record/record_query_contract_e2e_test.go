package record_test

import (
	"testing"
	"time"

	ormschema "github.com/domainry/domainry-orm/schema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestRecordQueryFilterProjectionAndLockOwnerContract(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()
	object := definitionmodel.ObjectSchema{Key: "work_item", Fields: []definitionmodel.FieldSchema{{Key: "status", Type: "select"}, {Key: "priority", Type: "integer"}, {Key: "secret", Type: "text"}}}
	createGeneratedRecordTable(t, store, object.Key,
		ormschema.Column("status", ormschema.Text()),
		ormschema.Column("priority", ormschema.BigInt()),
		ormschema.Column("secret", ormschema.Text()),
	)
	repository := recordStore(store)
	now := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
	for _, record := range []recordmodel.Record{
		{RecordID: "a", CreatedAt: now, UpdatedAt: now, Data: map[string]any{"status": "ready", "priority": 5, "secret": "hidden-a"}},
		{RecordID: "b", CreatedAt: now, UpdatedAt: now, Data: map[string]any{"status": "ready", "priority": 10, "secret": "hidden-b"}},
		{RecordID: "c", CreatedAt: now, UpdatedAt: now, Data: map[string]any{"status": "done", "priority": 20, "secret": "hidden-c"}},
	} {
		if err := repository.InsertRecord(t.Context(), "tenant-primary", object, record); err != nil {
			t.Fatal(err)
		}
	}
	filter := &recordmodel.RecordFilterExpression{Operator: "and", Children: []recordmodel.RecordFilterExpression{
		{Operator: "eq", Field: "status", Value: "ready"},
		{Operator: "gte", Field: "priority", Value: "5"},
	}}
	page, err := repository.ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 1), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, FilterExpression: filter, Sort: []recordmodel.RecordSortRule{{Field: "priority", Direction: "desc"}}, SelectFields: []string{"status"}, LockIntent: recordmodel.RecordQueryLockNone})
	if err != nil || page.Total != 2 || len(page.Items) != 1 || page.Items[0].RecordID != "b" || page.Items[0].Data["status"] != "ready" {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	if _, exists := page.Items[0].Data["secret"]; exists {
		t.Fatalf("projection leaked unselected field: %#v", page.Items[0].Data)
	}
	for _, lockIntent := range []string{recordmodel.RecordQueryLockForUpdate, recordmodel.RecordQueryLockForUpdateSkipLocked, "unknown"} {
		if _, err := repository.ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 1), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, LockIntent: lockIntent}); err == nil {
			t.Fatalf("ordinary list accepted transactional lock intent %q", lockIntent)
		}
	}
}
