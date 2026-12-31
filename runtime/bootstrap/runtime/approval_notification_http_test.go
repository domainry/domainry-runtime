package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	notificationsdk "github.com/domainry/domainry-notification-sdk"
	"github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-notification-sdk/remote"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/notificationpublication"
)

// The real SDK talks to the real inbox publisher through a loopback HTTP adapter.
// Only the transport acknowledgements are fault-injected, after the receiver
// commits the event. No outbound provider or live account is used.
func (p approvalProject) remotePublisher(t *testing.T) notificationsdk.Publisher {
	t.Helper()
	var mu sync.Mutex
	var firstID string
	var attempts int
	mux := http.NewServeMux()
	mux.HandleFunc("GET /notification/v1/descriptor", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(notificationsdk.Descriptor{
			ProtocolVersion: notificationsdk.CurrentProtocolVersion, Mode: notificationsdk.DeploymentModeSaaS, Audience: "runtime",
		})
	})
	mux.HandleFunc("POST /notification/v1/events:publish", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Domainry-Service-Credential") != "test-sender" || req.Header.Get("X-Domainry-Tenant-ID") != approvalTenant || req.Header.Get("X-Domainry-Application-Key") != "runtime" {
			http.Error(w, "unexpected authority", http.StatusForbidden)
			return
		}
		var intent contract.NotificationIntent
		if err := json.NewDecoder(req.Body).Decode(&intent); err != nil || intent.SourceEventID != p.id+":approved" || intent.TenantID != approvalTenant || intent.EventType != approvalEvent {
			t.Errorf("unexpected publication source %q: %v", intent.SourceEventID, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		event, created, err := p.module.Publisher().PublishIntent(req.Context(), intent)
		mu.Lock()
		defer mu.Unlock()
		attempts++
		if attempts == 1 {
			firstID = event.EventID
		}
		if err != nil || event.EventID == "" || event.EventID != firstID || created != (attempts == 1) {
			t.Errorf("publish attempt=%d created=%v event=%s err=%v", attempts, created, event.EventID, err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch attempts {
		case 1:
			http.Error(w, "ack lost after commit", http.StatusServiceUnavailable)
			return
		case 2:
			w.WriteHeader(http.StatusNoContent)
			return
		case 3:
			event.TenantID = "wrong-tenant"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"event": event, "created": created})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	factory := remote.NewFactory(remote.Config{
		BaseURL: server.URL, ServiceCredential: "test-sender", HTTPClient: server.Client(), Retry: remote.RetryPolicy{MaxAttempts: 1},
	})
	binding, err := factory.Open(t.Context(), notificationsdk.ApplicationRef{TenantID: approvalTenant, ApplicationKey: "runtime"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = binding.Close(context.Background()) })
	return binding.Publisher()
}

func (p approvalProject) checkPublication(t *testing.T, receipt, status string, attempts int) string {
	t.Helper()
	statement, args, err := query.NewTenantSelectBuilder(p.store.SQLRenderer, "_publication_outbox", approvalTenant).
		Columns("message_id", "status", "attempt_count", "remote_event_id", "last_error_code").
		Where(query.And(query.Equal("publication_type", "notification.saas"), query.Equal("application_key", "runtime"),
			query.Equal("source_event_id", p.id+":approved"))).Build()
	if err != nil {
		t.Fatal(err)
	}
	var id, state, eventID, code string
	var count int
	err = p.store.DB().QueryRowContext(t.Context(), statement, args...).Scan(&id, &state, &count, &eventID, &code)
	if err != nil || id != receipt || state != status || count != attempts || (eventID != "") != (status == "delivered") {
		t.Fatalf("message=%s receipt=%s state=%s attempts=%d remote=%q code=%s err=%v", id, receipt, state, count, eventID, code, err)
	}
	if (attempts == 2 || attempts == 3) && code != "notification.publication_ack_invalid" {
		t.Fatalf("invalid acknowledgement was not detected: %q", code)
	}
	return eventID
}

func TestApprovalNotificationRetryAfterReceiverCommit(t *testing.T) {
	p := openApprovalProject(t, true, approvalRule("stamp", "approved", "note", "checked"))
	first, err := p.approve(t)
	if err != nil {
		t.Fatal(err)
	}
	receipt := approvalReceipt(t, first)
	p.checkPublication(t, receipt, "queued", 0)
	p.checkOrder(t, "approved", "checked")
	publisher := p.remotePublisher(t)
	run := func(worker string, want int) {
		t.Helper()
		relay, err := notificationpublication.NewRelay(notificationpublication.NewPublicationOutboxStore(p.store), publisher, worker, p.clock)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := relay.ProcessDue(t.Context(), 10); err != nil || n != want {
			t.Fatalf("%s processed %d, want %d: %v", worker, n, want, err)
		}
	}
	for i, worker := range []string{"lost-ack", "empty-ack", "wrong-tenant"} {
		run(worker, 1)
		p.checkPublication(t, receipt, "queued", i+1)
		run("early-retry", 0)
		if replay, err := p.approve(t); err != nil || replay.InvocationID != first.InvocationID || approvalReceipt(t, replay) != receipt {
			t.Fatalf("approval replay changed on retry %d: %v", i+1, err)
		}
		p.clock.advance(time.Minute)
	}
	run("recovered", 1)
	remoteID := p.checkPublication(t, receipt, "delivered", 4)
	run("finished", 0)
	if n, err := p.workers.ProcessDueInboxEvents(t.Context(), 10); err != nil || n != 1 {
		t.Fatalf("inbox processed %d: %v", n, err)
	}
	if items := p.inbox(t); len(items) != 1 || items[0].EventID != remoteID || remoteID == receipt || items[0].Body != "Approved 42.00." {
		t.Fatalf("unexpected mailbox: %+v", items)
	}
	p.checkOrder(t, "approved", "checked")
	p.checkOneRun(t)
}
