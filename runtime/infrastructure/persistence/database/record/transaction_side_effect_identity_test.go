package record

import (
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	"path/filepath"
	"strings"
	"testing"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	transactioncontract "github.com/domainry/domainry-runtime/runtime/domain/transaction/contract"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestTransactionalSideEffectsRequireStableIdentity(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "transaction-side-effects.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	repository := NewRecordStore(store)

	tx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.insertAuditEventTx(t.Context(), tx, auditmodel.AuditEvent{Event: "record.updated"}); err == nil || !strings.Contains(err.Error(), "deterministic id") {
		t.Fatalf("missing audit identity error=%v", err)
	}
	_ = tx.Rollback()

	tx, err = store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.insertWorkflowIntentTx(t.Context(), tx, workflowmodel.WorkflowExecution{WorkflowKey: "notify"}); err == nil || !strings.Contains(err.Error(), "deterministic id") {
		t.Fatalf("missing workflow identity error=%v", err)
	}
	_ = tx.Rollback()

	tx, err = store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.insertPublicationHandoffTx(t.Context(), tx, publicationmodel.Message{TenantID: "tenant-a", ConnectorKey: "webhook", Operation: "notify"}); err == nil || !strings.Contains(err.Error(), "stable dedup key") {
		t.Fatalf("missing outbox dedup identity error=%v", err)
	}
	_ = tx.Rollback()

	message := publicationmodel.Message{TenantID: "tenant-a", ConnectorKey: "webhook", ConnectionKey: "primary", Operation: "notify", DedupKey: "record:1", Payload: map[string]any{}}
	wakeups := store.WorkerWakeups().Subscribe("runtime_publication_outbox", 1)
	operationContext, afterCommit := transactioncontract.WithAfterCommitRegistry(transactioncontract.WithActiveTransaction(t.Context()))
	tx, err = store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := repository.insertPublicationHandoffTx(operationContext, tx, message); err != nil {
		t.Fatal(err)
	}
	select {
	case locator := <-wakeups:
		t.Fatalf("outbox woke before commit: %#v", locator)
	default:
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	for _, hook := range afterCommit.Hooks() {
		if err := hook.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	var wantID string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT message_id FROM _publication_outbox WHERE tenant_id = ? AND dedup_key = ?`, message.TenantID, message.DedupKey).Scan(&wantID); err != nil || !strings.HasPrefix(wantID, "pubmsg_") {
		t.Fatalf("generated outbox message_id=%q err=%v", wantID, err)
	}
	var stored int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _worker_scopes WHERE owner = ? AND scope_key = ?`, "runtime_publication_outbox", message.TenantID).Scan(&stored); err != nil || stored != 1 {
		t.Fatalf("transactional outbox tenant recovery scope stored=%d err=%v", stored, err)
	}
	select {
	case locator := <-wakeups:
		if locator.TenantID != message.TenantID || locator.TaskID != wantID {
			t.Fatalf("outbox wake locator=%#v", locator)
		}
	default:
		t.Fatal("committed transactional outbox did not wake")
	}
}

func TestPublishCommittedWorkflowWakeupsOnlyForDurableContinuations(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "workflow-wakeup.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	repository := NewRecordStore(store)
	wakeups := store.WorkerWakeups().Subscribe("workflow_continuation", 2)
	repository.PublishCommittedWorkflowWakeups("tenant-a", []transactionmodel.RecordMutationCommit{
		{WorkflowIntents: []workflowmodel.WorkflowExecution{
			{ExecutionID: "initial-1"},
			{ExecutionID: "continuation-1", Result: map[string]any{"transactional_continuation": true}},
		}},
		{WorkflowStarts: []transactionmodel.WorkflowStartCommit{{Intent: workflowmodel.WorkflowExecution{ExecutionID: "continuation-2", Trigger: "agent_task_terminal", Result: map[string]any{"resume_explicit": true}}}}},
	})
	seen := map[string]bool{}
	for range 2 {
		select {
		case locator := <-wakeups:
			if locator.QueueKind != "workflow_continuation" || locator.TenantID != "tenant-a" {
				t.Fatalf("workflow wake locator=%#v", locator)
			}
			seen[locator.TaskID] = true
		default:
			t.Fatal("committed workflow intent did not wake")
		}
	}
	if !seen["continuation-1"] || !seen["continuation-2"] || seen["initial-1"] {
		t.Fatalf("workflow wakeups=%v", seen)
	}
}
