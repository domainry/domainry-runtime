package record

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	ormschema "github.com/domainry/domainry-orm/schema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestRecordStoreTenantIsolationContract(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "record-tenant.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	createTestRecordTable(t, store, "tenant_record", ormschema.Column("email", ormschema.Text()))
	if _, err := store.DB().Exec(`CREATE UNIQUE INDEX tenant_record_email_unique ON tenant_record(tenant_id, email)`); err != nil {
		t.Fatal(err)
	}

	if err := store.EnsureEvidenceSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	repository := NewRecordStore(store)
	object := definitionmodel.ObjectSchema{Key: "tenant_record", Fields: []definitionmodel.FieldSchema{{Key: "email", Type: "text", Unique: true}}}
	tenantA, tenantB := "tenant-a", "tenant-b"
	recordA := recordmodel.Record{RecordID: "shared-id", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Data: map[string]any{"email": "shared@example.com"}}
	recordB := recordmodel.Record{RecordID: "record-b", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Data: map[string]any{"email": "shared@example.com"}}
	if err := repository.InsertRecord(t.Context(), tenantA, object, recordA); err != nil {
		t.Fatal(err)
	}
	if err := repository.InsertRecord(t.Context(), tenantB, object, recordB); err != nil {
		t.Fatalf("tenant-scoped unique value must be reusable in another tenant: %v", err)
	}

	for _, tenantID := range []string{tenantA, tenantB} {
		page, err := repository.ListRecords(t.Context(), tenantID, object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 10), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted})
		if err != nil || page.Total != 1 || len(page.Items) != 1 {
			t.Fatalf("tenant %s list leaked or lost records: page=%+v err=%v", tenantID, page, err)
		}
		if _, leaked := page.Items[0].Data["tenant_id"]; leaked {
			t.Fatalf("tenant discriminator leaked into business data: %+v", page.Items[0].Data)
		}
		exists, err := repository.UniqueExists(t.Context(), tenantID, object.Key, "email", "", "shared@example.com")
		if err != nil || !exists {
			t.Fatalf("tenant %s unique lookup: exists=%v err=%v", tenantID, exists, err)
		}
	}

	recordA.Data["email"] = "tenant-a@example.com"
	recordA.UpdatedAt = "2026-01-02T00:00:00Z"
	if err := repository.CommitRecordMutation(t.Context(), tenantA, transactionmodel.RecordMutationCommit{Operation: "update", Object: object, Record: recordA, ExpectedUpdatedAt: "2026-01-01T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	unchangedB, found, err := repository.GetRecord(t.Context(), tenantB, object, recordB.RecordID)
	if err != nil || !found || unchangedB.Data["email"] != "shared@example.com" {
		t.Fatalf("tenant A update affected tenant B: record=%+v found=%v err=%v", unchangedB, found, err)
	}

	if err := repository.DeleteRecord(t.Context(), tenantA, object, recordA.RecordID); err != nil {
		t.Fatal(err)
	}
	if _, found, err := repository.GetRecord(t.Context(), tenantA, object, recordA.RecordID); err != nil || found {
		t.Fatalf("tenant A delete failed: found=%v err=%v", found, err)
	}
	if _, found, err := repository.GetRecord(t.Context(), tenantB, object, recordB.RecordID); err != nil || !found {
		t.Fatalf("tenant A delete affected tenant B: found=%v err=%v", found, err)
	}

	if _, err := repository.ListRecords(t.Context(), "", object, recordmodel.RecordListQuery{}); err == nil {
		t.Fatal("missing tenant scope must be rejected")
	}
}

func TestTwoRuntimeStoreInstancesProcessDifferentTenantsConcurrently(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "two-runtime-tenants.db")
	open := func() *database.RuntimeStore {
		store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: databasePath})
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	first, second := open(), open()
	defer first.Close()
	defer second.Close()
	if err := first.EnsureApplicationSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	createTestRecordTable(t, first, "two_runtime_tenant_record", ormschema.Column("value_text", ormschema.Text()))
	object := definitionmodel.ObjectSchema{Key: "two_runtime_tenant_record", Fields: []definitionmodel.FieldSchema{{Key: "value_text", Type: "text"}}}
	firstRepository, secondRepository := NewRecordStore(first), NewRecordStore(second)
	for _, seed := range []struct {
		repository RecordStore
		tenantID   string
		id         string
		value      string
	}{{firstRepository, "tenant-a", "record-a", "private-a"}, {secondRepository, "tenant-b", "record-b", "private-b"}} {
		if err := seed.repository.InsertRecord(t.Context(), seed.tenantID, object, recordmodel.Record{RecordID: seed.id, CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z", Data: map[string]any{"value_text": seed.value}}); err != nil {
			t.Fatal(err)
		}
	}
	start := make(chan struct{})
	errors := make(chan error, 2)
	var wait sync.WaitGroup
	wait.Add(2)
	go func() {
		defer wait.Done()
		<-start
		errors <- firstRepository.UpdateRecord(t.Context(), "tenant-a", object, recordmodel.Record{RecordID: "record-a", CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-02T00:00:00Z", Data: map[string]any{"value_text": "updated-a"}})
	}()
	go func() {
		defer wait.Done()
		<-start
		value, found, err := secondRepository.GetRecord(t.Context(), "tenant-b", object, "record-b")
		if err == nil && (!found || value.Data["value_text"] != "private-b") {
			err = fmt.Errorf("tenant-b read returned %+v found=%v", value, found)
		}
		errors <- err
	}()
	close(start)
	wait.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatalf("concurrent tenant processing: %v", err)
		}
	}
	for _, assertion := range []struct {
		store    *database.RuntimeStore
		tenantID string
		id       string
		value    string
	}{{second, "tenant-a", "record-a", "updated-a"}, {first, "tenant-b", "record-b", "private-b"}} {
		value, found, err := NewRecordStore(assertion.store).GetRecord(t.Context(), assertion.tenantID, object, assertion.id)
		if err != nil || !found || value.Data["value_text"] != assertion.value {
			t.Fatalf("cross-instance tenant read for %s: value=%+v found=%v err=%v", assertion.tenantID, value, found, err)
		}
	}
}
