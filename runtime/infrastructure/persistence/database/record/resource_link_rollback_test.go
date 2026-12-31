package record

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ormschema "github.com/domainry/domainry-orm/schema"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/publicationhandoff"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestResourceLinkRollbackAfterPublicationInsert(t *testing.T) {
	ctx := t.Context()
	db, e := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "links.db")})
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = db.EnsureRuntimeSchema(ctx); e != nil {
		t.Fatal(e)
	}
	obj := definitionmodel.ObjectSchema{Key: "service_order", Fields: []definitionmodel.FieldSchema{{Key: "name", Type: "text"}}}
	createTestRecordTable(t, db, obj.Key, ormschema.Column("name", ormschema.Text()))
	records := NewRecordStore(db)
	queue := publicationhandoff.NewPublicationStore(db)
	const tenant = "tenant-a"
	now := time.Now().UTC().Format(time.RFC3339Nano)
	record := recordmodel.Record{RecordID: "record-42", CreatedAt: now, UpdatedAt: now, Data: map[string]any{"name": "Mountain school"}}
	link := runtimeext.ResourceLink{Object: obj.Key, Record: record.RecordID, Kind: "booking", External: "booking-24", Actor: "manager", Source: "execution"}
	if e = link.Validate(); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(link)
	if e != nil {
		t.Fatal(e)
	}
	var payload map[string]any
	if e = json.Unmarshal(raw, &payload); e != nil {
		t.Fatal(e)
	}
	msg := publicationmodel.Message{TenantID: tenant, ConnectorKey: "appointment_scheduling", ConnectionKey: "visits", MessageID: "resource:execution:0", Operation: runtimeext.ResourceLinkOperation, DedupKey: "resource:execution:0", Payload: payload, RequestRef: link.Source, CreatedBy: link.Actor, RequestFingerprint: strings.Repeat("b", 64)}
	// The first link is valid. The following outbox write must fail inside the same transaction.
	invalid := msg
	invalid.MessageID = "resource:execution:1"
	invalid.DedupKey = ""
	commit := transactionmodel.RecordMutationCommit{Operation: "create", Object: obj, Record: record, Outbox: []publicationmodel.Message{msg, invalid}}
	if err := records.CommitRecordMutation(ctx, tenant, commit); err == nil || !strings.Contains(err.Error(), "stable dedup key") {
		t.Fatalf("wrong failure: %v", err)
	}
	check := func(want int) {
		t.Helper()
		_, found, err := records.GetRecord(ctx, tenant, obj, record.RecordID)
		if err != nil || found != (want == 1) {
			t.Fatal(found, err)
		}
		rows, err := queue.ListOutbox(ctx, tenant, msg.ConnectorKey, "", 10)
		if err != nil || len(rows) != want {
			t.Fatal(rows, err)
		}
		if want == 1 && (rows[0].Operation != msg.Operation || rows[0].MessageID != msg.MessageID || rows[0].Payload["record"] != record.RecordID) {
			t.Fatal(rows[0])
		}
	}
	check(0)
	commit.Outbox = commit.Outbox[:1]
	if e = records.CommitRecordMutation(ctx, tenant, commit); e != nil {
		t.Fatal(e)
	}
	check(1)
	if e = records.CommitRecordMutation(ctx, tenant, commit); e == nil {
		t.Fatal("duplicate mutation accepted")
	}
	check(1)
}
