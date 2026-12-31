package publicationhandoff

import (
	"path/filepath"
	"testing"
	"time"

	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestInvocationHandoffIsUniqueAndTenantScoped(t *testing.T) {
	ctx := t.Context()
	db, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "origin.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	store, worker := NewPublicationStore(db), NewWorkerStore(db)
	find := func(tenant string, want bool) {
		t.Helper()
		m, ok, e := store.GetInvocationHandoff(ctx, tenant, "inv")
		if e != nil || ok != want || ok && (m.TenantID != tenant || m.RequestRef != "op" || m.ConnectionKey != "letters" || m.Payload != nil) {
			t.Fatalf("%+v %v %v", m, ok, e)
		}
	}
	send := func(tenant, key string) {
		t.Helper()
		msg, e := store.InsertOutbox(ctx, tenant, publicationmodel.Message{ConnectorKey: "email", ConnectionKey: "letters", Operation: "send_email", RequestRef: "op", DedupKey: key, CreatedBy: "a", Payload: map[string]any{"secret": "hidden"}})
		if e != nil {
			t.Fatal(e)
		}
		now := time.Now().UTC().Format(time.RFC3339)
		claim, ok, e := worker.ClaimOutbox(ctx, tenant, msg.MessageID, "worker", now)
		if e != nil || !ok {
			t.Fatal(e)
		}
		if _, e = worker.UpdateOutboxStatus(ctx, tenant, msg.MessageID, "worker", claim.FencingToken, "accepted", "inv", "", now); e != nil {
			t.Fatal(e)
		}
	}
	find("tenant-a", false)
	send("tenant-a", "a")
	find("tenant-a", true)
	find("tenant-b", false)
	send("tenant-b", "b")
	find("tenant-a", true)
	send("tenant-a", "c")
	find("tenant-a", false)
	find("tenant-b", true)
}
