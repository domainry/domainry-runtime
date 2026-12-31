package record

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	ormdialect "github.com/domainry/domainry-orm/dialect"
	"github.com/domainry/domainry-orm/recordschema"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type observedTemporalEngine struct {
	persistencedriver.EngineProfile
	reservation persistencedriver.InvariantWriteProfile
	attempts    int
}

func (e *observedTemporalEngine) ReserveInvariantWrite(ctx context.Context, tx persistencedriver.SchemaDatabase, renderer ormdialect.Renderer, tenantID, table string) error {
	e.attempts++
	return e.reservation.ReserveInvariantWrite(ctx, tx, renderer, tenantID, table)
}

func TestTemporalWriteReservationAcquiresWriterBeforeReadingAndBoundsRetries(t *testing.T) {
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "slots.db"), DatabaseMaxOpenConns: 2, DatabaseLockTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	engine := &observedTemporalEngine{EngineProfile: store.RuntimeEngine, reservation: store.RuntimeEngine.(persistencedriver.InvariantWriteProfile)}
	store.RuntimeEngine = engine
	records := NewRecordStore(store)
	commits := []transactionmodel.RecordMutationCommit{{Object: definitionmodel.ObjectSchema{Key: "booking", Validations: []definitionmodel.ValidationSchema{{Type: "temporal_exclusion"}}}}}
	// Use the same ORM schema fixture as the record mutation tests.
	ddl, args, err := recordschema.NewTable(store.RuntimeRenderer(), "booking").Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(ctx, ddl, args...); err != nil {
		t.Fatal(err)
	}
	first, err := records.beginRecordMutationTx(ctx, "tenant-primary", commits)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Rollback()
	engine.attempts = 0
	if second, err := records.beginRecordMutationTx(ctx, "tenant-primary", commits); err == nil {
		_ = second.Rollback()
		t.Fatal("second writer acquired the empty slot")
	} else if engine.attempts != 3 || !store.IsTransientError(err) {
		t.Fatalf("attempts=%d error=%v", engine.attempts, err)
	}
	if err := first.Rollback(); err != nil {
		t.Fatal(err)
	}
	after, err := records.beginRecordMutationTx(ctx, "tenant-primary", commits)
	if err != nil {
		t.Fatal(err)
	}
	if err := after.Commit(); err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := records.beginRecordMutationTx(cancelled, "tenant-primary", commits); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
