package publicationhandoff

import (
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
