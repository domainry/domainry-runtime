package publicationhandoff

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/monitoringmodel"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestRuntimePublicationTraceDetailUsesOpaqueWorkspaceScopedExecution(t *testing.T) {
	runtimeStore, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "runtime-publication-trace.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer runtimeStore.Close()
	if err = runtimeStore.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	ledger := NewPublicationStore(runtimeStore)
	message, err := ledger.InsertOutbox(t.Context(), "workspace-private", publicationmodel.Message{
		MessageID: "customer-message-private", ConnectorKey: "connector-private", ConnectionKey: "connection-private", Operation: "operation-private",
		DedupKey: "dedup-private", Payload: map[string]any{"credential": "payload-private"}, CreatedBy: "actor-private",
	})
	if err != nil {
		t.Fatal(err)
	}
	worker := NewWorkerStore(runtimeStore)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC).Format(time.RFC3339)
	claimed, changed, err := worker.ClaimOutbox(t.Context(), message.WorkspaceID, message.MessageID, "lease-private", now)
	if err != nil || !changed || claimed.FencingToken != 1 {
		t.Fatalf("claimed=%+v changed=%v err=%v", claimed, changed, err)
	}
	completed, err := worker.UpdateOutboxStatus(t.Context(), message.WorkspaceID, message.MessageID, claimed.LeaseOwner, claimed.FencingToken, "accepted", "downstream-receipt-private", "", now)
	if err != nil || completed.Status != "accepted" {
		t.Fatalf("completed=%+v err=%v", completed, err)
	}
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: "runtime",
		OwnerExecutionID: message.TraceExecutionID, ContentReference: monitoringmodel.RuntimePublicationContentReference(message.TraceExecutionID),
		SpanKind: monitoringmodel.RuntimePublicationSpanKind, OperationKey: monitoringmodel.RuntimePublicationExecuteOperation, Attempt: intPointer(1),
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: message.WorkspaceID, SubjectID: "operator-private", RequestID: strings.Repeat("1", 32)}
	detail, err := ledger.RuntimeTraceDetail(t.Context(), request, principal)
	if err != nil || detail.ValidateFor(request) != nil {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	encoded, _ := json.Marshal(detail)
	text := string(encoded)
	for _, forbidden := range []string{message.WorkspaceID, message.MessageID, "connector-private", "connection-private", "operation-private", "dedup-private", "payload-private", "actor-private", "lease-private", "downstream-receipt-private", principal.SubjectID} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("private value %q escaped into detail: %s", forbidden, text)
		}
	}
	for _, required := range []string{`"kind":"integration"`, `"requested_attempt":1`, `"status":"accepted"`, `"failed_attempt_count":0`, `"downstream_receipt_present":true`} {
		if !strings.Contains(text, required) {
			t.Fatalf("authorized evidence %q missing: %s", required, text)
		}
	}

	request.ContentReference = monitoringmodel.RuntimePublicationContentReference("rtpub_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if _, err = ledger.RuntimeTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("forged reference err=%v", err)
	}
	request.ContentReference = monitoringmodel.RuntimePublicationContentReference(message.TraceExecutionID)
	principal.WorkspaceID = "another-workspace"
	if _, err = ledger.RuntimeTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("cross-workspace detail err=%v", err)
	}
	principal.WorkspaceID = message.WorkspaceID
	request.Attempt = intPointer(2)
	if _, err = ledger.RuntimeTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("future attempt detail err=%v", err)
	}
}

func intPointer(value int) *int { return &value }
