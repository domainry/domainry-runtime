package record_test

import (
	ormschema "github.com/domainry/domainry-orm/schema"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

	. "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"

	"os"
	"path/filepath"
	"testing"

	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func recordStore(store *RuntimeStore) recordpersistence.RecordStore {
	return recordpersistence.NewRecordStore(store)
}

func TestListRecordsComposesStableOrgScopeWithSearchFiltersPaginationAndSorting(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()

	createGeneratedRecordTable(t, store, "scoped_record",
		ormschema.Column("name", ormschema.Text()).NotNull(),
		ormschema.Column("status", ormschema.Text()).NotNull(),
	)

	object := definitionmodel.ObjectSchema{
		Key:  "scoped_record",
		Name: "Scoped Record",
		Fields: []definitionmodel.FieldSchema{
			{Key: "name", Name: "Name", Type: "text"},
			{Key: "status", Name: "Status", Type: "select"},
		},
	}
	insertGeneratedScopedRecord(t, store, object, "r1", "Alpha North", "active", "sales")
	insertGeneratedScopedRecord(t, store, object, "r2", "Beta North", "active", "enterprise")
	insertGeneratedScopedRecord(t, store, object, "r3", "Gamma North", "active", "support")
	insertGeneratedScopedRecord(t, store, object, "r4", "Zeta North", "inactive", "sales")
	insertGeneratedScopedRecord(t, store, object, "r5", "Outside North", "active", "sales-east")
	insertGeneratedScopedRecord(t, store, object, "r6", "Aardvark South", "active", "sales")
	insertGeneratedScopedRecord(t, store, object, "r10", "Null North", "active", "")
	orgScope := recordmodel.RecordScopeExpression{Operator: "in", FieldKey: "owner_org_id", Values: []string{"sales", "enterprise"}}

	firstPage, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination:        recordmodel.CursorPage("", 1, true),
		Search:            "North",
		SearchFields:      []string{"name"},
		Filters:           map[string]any{"status": "active"},
		Sort:              []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
		AuthorizationMode: recordmodel.RecordQueryAuthorizationPredicate, RootObjectKey: object.Key, ScopeExpression: &orgScope,
	})
	if err != nil {
		t.Fatalf("list first scoped page: %v", err)
	}
	page, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination:        recordmodel.CursorPage(firstPage.NextCursor, 1, false),
		Search:            "North",
		SearchFields:      []string{"name"},
		Filters:           map[string]any{"status": "active"},
		Sort:              []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
		AuthorizationMode: recordmodel.RecordQueryAuthorizationPredicate, RootObjectKey: object.Key, ScopeExpression: &orgScope,
	})
	if err != nil {
		t.Fatalf("list second scoped page: %v", err)
	}
	if page.PageSize != 1 || page.Total != 2 || page.HasNext {
		t.Fatalf("expected second page of two scoped matches, got %#v", page)
	}
	if len(page.Items) != 1 || page.Items[0].RecordID != "r2" {
		t.Fatalf("expected sorted second scoped record r2, got %#v", page.Items)
	}

	insertGeneratedScopedRecord(t, store, object, "r7", "Special North", "active", "sales_%")
	insertGeneratedScopedRecord(t, store, object, "r8", "Special Child North", "active", "special-child")
	insertGeneratedScopedRecord(t, store, object, "r9", "Special Leak North", "active", "sales-aa")
	specialScope := recordmodel.RecordScopeExpression{Operator: "in", FieldKey: "owner_org_id", Values: []string{"sales_%", "special-child"}}
	specialPage, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 10),
		Search:            "Special",
		SearchFields:      []string{"name"},
		Filters:           map[string]any{"status": "active"},
		Sort:              []recordmodel.RecordSortRule{{Field: "name", Direction: "asc"}},
		AuthorizationMode: recordmodel.RecordQueryAuthorizationPredicate, RootObjectKey: object.Key, ScopeExpression: &specialScope,
	})
	if err != nil {
		t.Fatalf("list special-character scoped records: %v", err)
	}
	if specialPage.Total != 2 || len(specialPage.Items) != 2 || specialPage.Items[0].RecordID != "r8" || specialPage.Items[1].RecordID != "r7" {
		t.Fatalf("expected escaped LIKE query to include only exact and child special-character paths, got %#v", specialPage)
	}

	batchPage, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 10), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Filters: map[string]any{"record_id__in": []any{"r1", "r3"}}, Sort: []recordmodel.RecordSortRule{{Field: "id", Direction: "asc"}}})
	if err != nil {
		t.Fatalf("list records by batched IDs: %v", err)
	}
	if batchPage.Total != 2 || len(batchPage.Items) != 2 || batchPage.Items[0].RecordID != "r1" || batchPage.Items[1].RecordID != "r3" {
		t.Fatalf("expected generic id__in batch filter, got %#v", batchPage)
	}
	offsetPage, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination: recordmodel.OffsetPage(2, 2), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil {
		t.Fatalf("list numbered offset page: %v", err)
	}
	if offsetPage.Page != 2 || offsetPage.PageSize != 2 || offsetPage.Total != 10 || !offsetPage.HasNext || len(offsetPage.Items) != 2 || offsetPage.Items[0].RecordID != "r3" || offsetPage.Items[1].RecordID != "r4" {
		t.Fatalf("expected stable second numbered page, got %#v", offsetPage)
	}
	firstWithoutTotal, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination: recordmodel.CursorPage("", 2, false), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil || firstWithoutTotal.Total != 0 || !firstWithoutTotal.HasNext || len(firstWithoutTotal.Items) != 2 {
		t.Fatalf("expected count-free first page with lookahead, got %#v err=%v", firstWithoutTotal, err)
	}
	cursorPage, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination: recordmodel.CursorPage(firstWithoutTotal.NextCursor, 2, false), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Sort: []recordmodel.RecordSortRule{{Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil || len(cursorPage.Items) != 2 || cursorPage.Items[0].RecordID <= firstWithoutTotal.Items[1].RecordID {
		t.Fatalf("expected keyset page strictly after cursor, got %#v err=%v", cursorPage, err)
	}
	firstByName, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination: recordmodel.CursorPage("", 2, false), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Sort: []recordmodel.RecordSortRule{{Field: "name", Direction: "asc"}, {Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil || firstByName.NextCursor == "" {
		t.Fatalf("expected composite name cursor, got %#v err=%v", firstByName, err)
	}
	secondByName, err := recordStore(store).ListRecords(t.Context(), "tenant-primary", object, recordmodel.RecordListQuery{
		Pagination: recordmodel.CursorPage(firstByName.NextCursor, 2, false), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, Sort: []recordmodel.RecordSortRule{{Field: "name", Direction: "asc"}, {Field: recordmodel.IDField, Direction: "asc"}},
	})
	if err != nil || len(secondByName.Items) != 2 {
		t.Fatalf("expected composite cursor continuation, got %#v err=%v", secondByName, err)
	}
}

func TestUpdateRecordWherePreventsStaleRecordTimerLeaseClaim(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()

	createGeneratedRecordTable(t, store, "record_timer_claim",
		ormschema.Column("status", ormschema.Text()).NotNull(),
		ormschema.Column("lease_owner", ormschema.Text()),
		ormschema.Column("lease_expires_at", ormschema.BigInt()),
		ormschema.Column("attempt", ormschema.Decimal(38, 10)),
	)
	object := definitionmodel.ObjectSchema{
		Key:  "record_timer_claim",
		Name: "Record Timer Claim",
		Fields: []definitionmodel.FieldSchema{
			{Key: "status", Name: "Status", Type: "text"},
			{Key: "lease_owner", Name: "Lease Owner", Type: "text"},
			{Key: "lease_expires_at", Name: "Lease Expires At", Type: "datetime"},
			{Key: "attempt", Name: "Attempt", Type: "number"},
		},
	}
	record := recordmodel.Record{
		RecordID:  "timer_1",
		CreatedAt: "2026-01-01T00:00:00Z",
		UpdatedAt: "2026-01-01T00:00:00Z",
		Data: map[string]any{
			"status":           "retrying",
			"lease_owner":      "",
			"lease_expires_at": "",
			"attempt":          1,
		},
	}
	if err := recordStore(store).InsertRecord(t.Context(), "tenant-primary", object, record); err != nil {
		t.Fatalf("insert record timer claim: %v", err)
	}

	claimed := record
	claimed.UpdatedAt = "2026-01-01T00:00:01Z"
	claimed.Data["status"] = "leased"
	claimed.Data["lease_owner"] = "worker:a"
	claimed.Data["lease_expires_at"] = "2026-01-01T00:05:01Z"
	ok, err := recordStore(store).UpdateRecordWhere(t.Context(), "tenant-primary", object, claimed, map[string]any{"status": "retrying", "lease_expires_at": ""})
	if err != nil {
		t.Fatalf("first conditional update: %v", err)
	}
	if !ok {
		t.Fatalf("expected first record timer lease claim to succeed")
	}

	stale := record
	stale.UpdatedAt = "2026-01-01T00:00:02Z"
	stale.Data["status"] = "leased"
	stale.Data["lease_owner"] = "worker:b"
	stale.Data["lease_expires_at"] = "2026-01-01T00:05:02Z"
	ok, err = recordStore(store).UpdateRecordWhere(t.Context(), "tenant-primary", object, stale, map[string]any{"status": "retrying", "lease_expires_at": ""})
	if err != nil {
		t.Fatalf("second conditional update: %v", err)
	}
	if ok {
		t.Fatalf("expected stale record timer lease claim to be rejected")
	}
}

func TestMigrationStatusAndPing(t *testing.T) {
	store := openStoreForGeneratedListTest(t)
	defer store.Close()

	if err := store.DB().PingContext(t.Context()); err != nil {
		t.Fatalf("ping store: %v", err)
	}
	status, err := store.MigrationStatus(t.Context())
	if err != nil {
		t.Fatalf("migration status: %v", err)
	}
	if !status.Current || status.Expected != 1 || status.Applied != 1 || status.Pending != 0 {
		t.Fatalf("expected current migration status, got %#v", status)
	}
	if len(status.ExpectedPaths) != 1 || status.ExpectedPaths[0] != "001_empty.sql" {
		t.Fatalf("expected migration path 001_empty.sql, got %#v", status.ExpectedPaths)
	}
	if len(status.AppliedPaths) != 1 || status.AppliedPaths[0] != "001_empty.sql" {
		t.Fatalf("expected applied migration path 001_empty.sql, got %#v", status.AppliedPaths)
	}
	if status.LastAppliedAt == "" {
		t.Fatalf("expected last applied timestamp, got %#v", status)
	}
}

func TestPendingMigrationCreatesSQLiteBackupWhenDataExists(t *testing.T) {
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "app.db")
	migrationDir := filepath.Join(tempDir, "migrations")
	backupDir := filepath.Join(tempDir, "backups")
	if err := os.MkdirAll(migrationDir, 0o755); err != nil {
		t.Fatalf("mkdir migrations: %v", err)
	}
	firstMigration := filepath.Join(migrationDir, "001_init.sql")
	if err := os.WriteFile(firstMigration, []byte(`
CREATE TABLE IF NOT EXISTS "customer" (
  "id" TEXT PRIMARY KEY,
  "created_at" BIGINT NOT NULL,
  "updated_at" BIGINT NOT NULL,
  "name" TEXT NOT NULL
);
INSERT INTO "customer" ("id", "created_at", "updated_at", "name") VALUES ('c1', 1767225600000, 1767225600000, 'Ada');
`), 0644); err != nil {
		t.Fatalf("write first migration: %v", err)
	}
	store, err := OpenContext(t.Context(), config.Config{
		DatabaseDriver:     "sqlite",
		DBPath:             dbPath,
		MigrationDir:       migrationDir,
		MigrationBackupDir: backupDir,
	})
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close initial store: %v", err)
	}
	if err := os.WriteFile(filepath.Join(migrationDir, "002_add_phone.sql"), []byte(`ALTER TABLE "customer" ADD COLUMN "phone" TEXT;`), 0644); err != nil {
		t.Fatalf("write second migration: %v", err)
	}
	upgraded, err := OpenContext(t.Context(), config.Config{
		DatabaseDriver:     "sqlite",
		DBPath:             dbPath,
		MigrationDir:       migrationDir,
		MigrationBackupDir: backupDir,
	})
	if err != nil {
		t.Fatalf("open upgraded store: %v", err)
	}
	defer upgraded.Close()
	backups, err := os.ReadDir(backupDir)
	if err != nil {
		t.Fatalf("read backup dir: %v", err)
	}
	if len(backups) != 1 {
		t.Fatalf("expected one sqlite migration backup, got %#v", backups)
	}
	status, err := upgraded.MigrationStatus(t.Context())
	if err != nil {
		t.Fatalf("migration status: %v", err)
	}
	if !status.Current || status.Applied != 2 {
		t.Fatalf("expected two applied migrations after backup, got %#v", status)
	}
}

func openStoreForGeneratedListTest(t *testing.T) *RuntimeStore {
	t.Helper()
	tempDir := t.TempDir()
	migrationPath := filepath.Join(tempDir, "001_empty.sql")
	if err := os.WriteFile(migrationPath, []byte("-- generated storage test migration\n"), 0644); err != nil {
		t.Fatalf("write migration: %v", err)
	}
	store, err := OpenContext(t.Context(), config.Config{
		DatabaseDriver: "sqlite",
		DBPath:         filepath.Join(tempDir, "app.db"),
		MigrationSQL:   migrationPath,
	})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if err := store.EnsureApplicationSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func insertGeneratedScopedRecord(t *testing.T, store *RuntimeStore, object definitionmodel.ObjectSchema, id, name, status, orgID string) {
	t.Helper()
	if err := recordStore(store).InsertRecord(t.Context(), "tenant-primary", object, recordmodel.Record{
		RecordID:   id,
		CreatedAt:  "2026-01-01T00:00:00Z",
		UpdatedAt:  "2026-01-01T00:00:00Z",
		OwnerOrgID: orgID,
		Data: map[string]any{
			"name":   name,
			"status": status,
		},
	}); err != nil {
		t.Fatalf("insert %s: %v", id, err)
	}
}
