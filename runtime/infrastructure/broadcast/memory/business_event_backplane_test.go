package memory

import (
	"context"
	"testing"

	businesseventmodel "github.com/domainry/domainry-runtime/runtime/domain/businessevent/model"
)

func TestBusinessEventBackplaneIsolatesTenantsAndBoundsReplay(t *testing.T) {
	backplane := NewBusinessEventBackplane(2, 2)
	var cursors []string
	for _, objectKey := range []string{"one", "two", "three"} {
		event, err := backplane.Publish(t.Context(), businesseventmodel.BusinessEvent{TenantID: "tenant-a", Type: businesseventmodel.EventTypeRefresh, ObjectKey: objectKey})
		if err != nil || event.ID == "" {
			t.Fatalf("empty cursor or publish error: %v", err)
		}
		cursors = append(cursors, event.ID)
	}
	if event, err := backplane.Publish(t.Context(), businesseventmodel.BusinessEvent{TenantID: "tenant-b", Type: businesseventmodel.EventTypeRefresh}); err != nil || event.ID == "" || event.ID == cursors[0] {
		t.Fatalf("tenant-b cursor=%q err=%v", event.ID, err)
	}

	evicted, err := backplane.Open(t.Context(), "tenant-a", cursors[0])
	if err != nil {
		t.Fatal(err)
	}
	defer evicted.Close()
	if !evicted.NeedsResync || evicted.CurrentEvent != cursors[2] || len(evicted.Replay) != 0 {
		t.Fatalf("unexpected evicted replay: %+v", evicted)
	}

	replayed, err := backplane.Open(t.Context(), "tenant-a", cursors[1])
	if err != nil {
		t.Fatal(err)
	}
	defer replayed.Close()
	if replayed.NeedsResync || len(replayed.Replay) != 1 || replayed.Replay[0].ObjectKey != "three" {
		t.Fatalf("unexpected replay: %+v", replayed)
	}
}

func TestBusinessEventBackplaneEvictsSlowConsumerAndCleansCancellation(t *testing.T) {
	backplane := NewBusinessEventBackplane(4, 1)
	ctx, cancel := context.WithCancel(t.Context())
	subscription, err := backplane.Open(ctx, "tenant-a", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = backplane.Publish(t.Context(), businesseventmodel.BusinessEvent{TenantID: "tenant-a", Type: businesseventmodel.EventTypeRefresh})
	_, _ = backplane.Publish(t.Context(), businesseventmodel.BusinessEvent{TenantID: "tenant-a", Type: businesseventmodel.EventTypeRefresh})
	<-subscription.Events
	if _, ok := <-subscription.Events; ok {
		t.Fatal("slow subscriber channel remained open")
	}
	cancel()
	subscription.Close()
}
