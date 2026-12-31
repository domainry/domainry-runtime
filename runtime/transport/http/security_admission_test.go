package http

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestExpiringIPBlocklistExpires(t *testing.T) {
	list := NewExpiringIPBlocklist()
	if err := list.BlockIP("2001:db8::1", 20*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	allowed, _, err := list.AllowIP(t.Context(), "2001:0db8:0:0:0:0:0:1")
	if err != nil || allowed {
		t.Fatalf("expected blocked address, allowed=%v err=%v", allowed, err)
	}
	time.Sleep(30 * time.Millisecond)
	allowed, _, err = list.AllowIP(t.Context(), "2001:db8::1")
	if err != nil || !allowed {
		t.Fatalf("expected expired block, allowed=%v err=%v", allowed, err)
	}
}

func TestIPBlocklistMiddlewareRejectsBeforeHandler(t *testing.T) {
	list := NewExpiringIPBlocklist()
	if err := list.BlockIP("192.0.2.10", time.Minute); err != nil {
		t.Fatal(err)
	}
	router := NewHTTPRouter(HTTPRouterConfig{ListenerGroupPolicies: map[ListenerRouteGroup]ListenerRouteGroupPolicy{ListenerRouteGroupPublic: {}}}, HTTPRouterDependencies{SecurityAdmission: list})
	called := false
	handler := router.withListenerRouteGroupPolicy(ListenerRouteGroupPublic, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	req := httptest.NewRequest(http.MethodGet, "http://runtime.test/", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || called {
		t.Fatalf("status=%d called=%v", rec.Code, called)
	}
}

func TestSQLSecurityAdmissionPersistsAndExpiresBlocks(t *testing.T) {
	db, err := sql.Open("sqlite", "file:security-admission-test?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := NewSQLSecurityAdmission(db, "sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if err := first.BlockIP("192.0.2.42", 30*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	second, err := NewSQLSecurityAdmission(db, "sqlite")
	if err != nil {
		t.Fatal(err)
	}
	allowed, _, err := second.AllowIP(t.Context(), "192.0.2.42")
	if err != nil || allowed {
		t.Fatalf("expected persisted block, allowed=%v err=%v", allowed, err)
	}
	time.Sleep(40 * time.Millisecond)
	allowed, _, err = second.AllowIP(t.Context(), "192.0.2.42")
	if err != nil || !allowed {
		t.Fatalf("expected expired persisted block, allowed=%v err=%v", allowed, err)
	}
}

func TestSQLSecurityAdmissionPostgresBindParameters(t *testing.T) {
	admission := &SQLSecurityAdmission{dialect: "postgres"}
	if got := admission.bind("SELECT * FROM t WHERE ip = ? AND expires_at > ?"); got != "SELECT * FROM t WHERE ip = $1 AND expires_at > $2" {
		t.Fatalf("bound query=%q", got)
	}
}
