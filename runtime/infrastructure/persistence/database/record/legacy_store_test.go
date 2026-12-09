package record

import (
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"

	"context"
	"errors"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

	"testing"

	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestRecordCompatibilityAPIsRejectCancelledContext(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: t.TempDir() + "/records.db"})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := NewRecordStore(store)
	object := definitionmodel.ObjectSchema{Key: "record_cancel", Fields: []definitionmodel.FieldSchema{{Key: "name", Type: "text"}}}
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TABLE record_cancel (tenant_id TEXT NOT NULL, id TEXT PRIMARY KEY, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, name TEXT)`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := repository.ListRecords(ctx, "tenant-primary", object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 10), AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ListRecords error = %v", err)
	}
	if _, err := repository.UniqueExists(ctx, "tenant-primary", object.Key, "name", "", "never"); !errors.Is(err, context.Canceled) {
		t.Fatalf("UniqueExists error = %v", err)
	}
}
