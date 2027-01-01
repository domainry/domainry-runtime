package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/broadcast/memory"
	"github.com/domainry/domainry-runtime/runtime/transport/http/businessevents"
)

// Stop after the replay window has flushed. This uses the actual HTTP
// subscription and cancellation paths without a listener or timing sleeps.
type replayRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w replayRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}

func TestTenantEventReplay(t *testing.T) {
	newRouter := func() *HTTPRouter {
		router := &HTTPRouter{}
		router.configureBusinessEvents(HTTPRouterConfig{}, memory.NewBusinessEventBackplane(8, 4))
		return router
	}
	router := newRouter()
	publish := func(tenant, object string) string {
		e, err := router.PublishBusinessEvent(t.Context(), tenant, object, "mutation")
		if err != nil || e.ID == "" {
			t.Fatalf("publish %q: %+v %v", tenant, e, err)
		}
		return e.ID
	}
	replay := func(tenant, cursor string) string {
		t.Helper()
		mux := http.NewServeMux()
		router.businessEventHTTP.RegisterRoutes(mux)
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, businessevents.Route, nil)
		req.Header.Set("Last-Event-ID", cursor)
		req.Header.Set("Authorization", "Bearer test-session")
		req = requestWithPrincipal(req, principalmodel.Principal{Principal: identitysdk.Principal{Known: true, UserID: "same-user", TenantID: tenant}})
		w := replayRecorder{httptest.NewRecorder(), cancel}
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK || !w.Flushed || ctx.Err() != context.Canceled || router.businessEvents.Snapshot(t.Context()).ActiveConnections != 0 {
			t.Fatalf("replay status=%d flushed=%v err=%v", w.Code, w.Flushed, ctx.Err())
		}
		return w.Body.String()
	}

	a := publish("tenant-a", "start")
	b := publish("tenant-b", "start")
	nextA := publish("tenant-a", "purchase")
	nextB := publish("tenant-b", "invoice")
	for _, tc := range []struct{ tenant, cursor, next, object string }{
		{"tenant-a", a, nextA, "purchase"}, {"tenant-b", b, nextB, "invoice"},
	} {
		body := replay(tc.tenant, tc.cursor)
		if strings.Count(body, "event: ") != 1 || !strings.Contains(body, "id: "+tc.next+"\nevent: business.refresh\n") || !strings.Contains(body, `"object_key":"`+tc.object+`"`) || strings.Contains(body, "tenant-") {
			t.Fatalf("unexpected replay for %s: %s", tc.tenant, body)
		}
		if tail := replay(tc.tenant, tc.next); strings.Contains(tail, "event: ") {
			t.Fatalf("redelivery: %s", tail)
		}
	}
	assertResync := func(from, body string) {
		t.Helper()
		if strings.Count(body, "event: ") != 1 || !strings.Contains(body, "event: business.resync\n") || strings.Contains(body, "object_key") {
			t.Errorf("%s cursor did not force an authoritative refetch: %s", from, body)
		}
	}
	assertResync("other tenant", replay("tenant-b", a))
	router = newRouter()
	publish("tenant-a", "after_restart")
	assertResync("previous process", replay("tenant-a", a))
}
