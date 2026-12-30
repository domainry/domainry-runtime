package composition

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	sdk "github.com/domainry/domainry-integration-sdk"
	handoff "github.com/domainry/domainry-runtime/runtime/application/publicationhandoff"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	publication "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/publicationhandoff"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type delayedOwner struct {
	sdk.Delivery
	requests chan sdk.DeliveryRequest
}

func (o delayedOwner) Accept(_ context.Context, req sdk.DeliveryRequest) (sdk.DeliveryReceipt, error) {
	o.requests <- req
	return sdk.DeliveryReceipt{MessageID: req.MessageID, InvocationID: "invocation-42", Status: sdk.DeliveryStatusSucceeded}, nil
}

func TestRecoverPublicationAfterProducerShutdown(t *testing.T) {
	owner := delayedOwner{requests: make(chan sdk.DeliveryRequest, 2)}
	ref := recoverPublication(t, owner)
	if ref != "invocation-42" || len(owner.requests) != 1 {
		t.Fatalf("owner ref=%q calls=%d", ref, len(owner.requests))
	}
	r := <-owner.requests
	if r.MessageID != "notice-42" || r.DeduplicationKey != "order-42" || r.TenantID != "tenant-a" || r.ConnectionKey != "mail" || r.ConnectorKey != "email" || r.Operation != "send_email" {
		t.Fatal("lost delivery identity")
	}
}

// No producer wakeup reaches the second worker. Recovery must use the committed
// row and keep only the owner's invocation reference as handoff evidence.
func recoverPublication(t *testing.T, owner sdk.Delivery) string {
	t.Helper()
	ctx := t.Context()
	cfg := config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "runtime.db")}
	producer, err := database.OpenContext(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = producer.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	enqueue := handoff.NewPublicationHandoffApplicationService(handoff.Dependencies{Repository: publication.NewPublicationStore(producer)})
	req := sdk.DeliveryRequest{MessageID: "notice-42", DeduplicationKey: "order-42", TenantID: "tenant-a", ConnectionKey: "mail", ConnectorKey: "email", Operation: "send_email", Payload: []byte(`{"to":["buyer@example.invalid"],"subject":"Receipt","text":"order-42"}`)}
	ack, err := enqueue.Accept(ctx, req, "actor")
	if err != nil || ack.Status != sdk.DeliveryStatusAccepted || ack.InvocationID != "" {
		t.Fatalf("enqueue %+v %v", ack, err)
	}
	if err = producer.Close(); err != nil {
		t.Fatal(err)
	}
	recovered, err := database.OpenContext(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer recovered.Close()
	ledger := publication.NewPublicationStore(recovered)
	service := handoff.NewPublicationHandoffApplicationService(handoff.Dependencies{Repository: ledger, WorkerRepository: publication.NewWorkerStore(recovered), Delivery: runtimePublicationDelivery{external: owner}})
	workerCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	done := service.StartWorker(workerCtx, time.Minute, 1)
	defer func() { stop(); <-done }()
	for {
		msg, ok, err := ledger.GetOutbox(ctx, req.TenantID, req.MessageID)
		if err != nil || !ok {
			t.Fatalf("read publication %v %v", ok, err)
		}
		if msg.Status == "accepted" {
			return msg.ResponseRef
		}
		if workerCtx.Err() != nil || msg.Status == "failed" {
			t.Fatalf("recovery status=%s error=%s", msg.Status, msg.Error)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
