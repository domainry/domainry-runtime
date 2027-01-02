package publicationhandoff

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/schema"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func openPublicationDB(t *testing.T) *database.RuntimeStore {
	t.Helper()
	db, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "queue.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestOutboxRollsBackWhenScopeRegistrationFails(t *testing.T) {
	db := openPublicationDB(t)
	// Install only the outbox schema, so the real scope write must fail.
	if err := schema.EnsureEvidenceSchema(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	store := NewPublicationStore(db)
	msg := publicationmodel.Message{MessageID: "first", ConnectorKey: "crm", Operation: "upsert", DedupKey: "order-1"}
	if _, err := store.InsertOutbox(t.Context(), "acme", msg); err == nil || !strings.Contains(err.Error(), "_worker_scopes") {
		t.Fatalf("expected missing discovery table, got %v", err)
	}
	if _, found, err := store.GetOutbox(t.Context(), "acme", msg.MessageID); err != nil || found {
		t.Fatalf("message persisted without worker scope: found=%v err=%v", found, err)
	}
	if err := db.EnsureEvidenceSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertOutbox(t.Context(), "acme", msg); err != nil {
		t.Fatal(err)
	}
	due, err := NewWorkerStore(db).ListDueOutbox(t.Context(), principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "verify retry"), 1, "")
	if err != nil || len(due) != 1 || due[0].MessageID != msg.MessageID {
		t.Fatalf("retry not discoverable: %v %v", due, err)
	}
}

func TestOutboxRecoveryRotatesTenantsAcrossFullBatches(t *testing.T) {
	db := openPublicationDB(t)
	if err := db.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	store, worker := NewPublicationStore(db), NewWorkerStore(db)
	// More continuously busy tenants than free slots, including a page boundary.
	const tenants = 35
	for i := range tenants {
		tenant := fmt.Sprintf("tenant-%02d", i)
		if _, err := store.InsertOutbox(t.Context(), tenant, publicationmodel.Message{
			MessageID: tenant + "-1", ConnectorKey: "crm", Operation: "upsert", DedupKey: "order-1",
		}); err != nil {
			t.Fatal(err)
		}
	}
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "check recovery fairness")
	now := time.Now().UTC().Format(time.RFC3339)
	const slots = 3
	seen := map[string]bool{}
	for i := 0; i < tenants; i += slots {
		due, err := worker.ListDueOutbox(t.Context(), scope, slots, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(due) != slots {
			t.Fatalf("only %d of %d slots filled across page boundary", len(due), slots)
		}
		// Leave every item due. No tenant can depend on a neighbor going idle.
		for _, msg := range due {
			seen[msg.TenantID] = true
		}
	}
	if len(seen) != tenants {
		t.Fatalf("only %d of %d busy tenants received a slot", len(seen), tenants)
	}
}

func TestSQLiteWorkerQueuesOnlyLeaseWrites(t *testing.T) {
	db := openPublicationDB(t)
	if err := db.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	ledger := NewPublicationStore(db)
	msg, err := ledger.InsertOutbox(t.Context(), "acme", publicationmodel.Message{
		MessageID: "order-1", ConnectorKey: "crm", Operation: "upsert", DedupKey: "order-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorkerStore(db)
	if cap(worker.sqliteWriter) != 1 {
		t.Fatal("SQLite lease statements must share a single writer")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	// Simulate an occupied slot. A waiting copy must honor cancellation
	// without reserving a connection or submitting a delayed mutation.
	worker.sqliteWriter <- struct{}{}
	copyStore := worker
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, claimed, err := copyStore.ClaimOutbox(ctx, "acme", msg.MessageID, "cancelled", now); claimed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting claim: claimed=%v err=%v", claimed, err)
	}
	if row, found, err := ledger.GetOutbox(t.Context(), "acme", msg.MessageID); err != nil || !found || row.Status != "queued" || row.FencingToken != 0 {
		t.Fatalf("cancelled claim changed the row: %+v %v", row, err)
	}
	// Another dispatcher has its own slot. Its durable claim still fences
	// the first one when that local slot becomes available again.
	other := NewWorkerStore(db)
	row, claimed, err := other.ClaimOutbox(t.Context(), "acme", msg.MessageID, "other", now)
	if err != nil || !claimed || row.FencingToken != 1 {
		t.Fatalf("independent claim failed: %+v %v", row, err)
	}
	<-worker.sqliteWriter
	if _, claimed, err := worker.ClaimOutbox(t.Context(), "acme", msg.MessageID, "late", now); err != nil || claimed {
		t.Fatalf("second owner claimed a live lease: claimed=%v err=%v", claimed, err)
	}
	if _, err := other.UpdateOutboxStatus(t.Context(), "acme", msg.MessageID, "other", row.FencingToken, "accepted", "receipt", "", now); err != nil {
		t.Fatal(err)
	}
}
