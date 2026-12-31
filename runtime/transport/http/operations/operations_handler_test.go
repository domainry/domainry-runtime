package operations

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func TestIdempotencyOperationRoutesAreAdminProtected(t *testing.T) {
	handler := NewOperationsHandler(OperationsDependencies{Authenticated: func(http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }
	}})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/operations/idempotency/receipts", nil),
		httptest.NewRequest(http.MethodPost, "/operations/idempotency/receipts/record/receipt-1/retry", nil),
		httptest.NewRequest(http.MethodPost, "/operations/idempotency/receipts/record/receipt-1/reset", nil),
	} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s %s status=%d", request.Method, request.URL.Path, response.Code)
		}
	}
}

type securityAdmissionProbe struct {
	blockedIP string
	duration  time.Duration
	unblocked string
}

func (p *securityAdmissionProbe) BlockIP(ip string, duration time.Duration) error {
	p.blockedIP, p.duration = ip, duration
	return nil
}
func (p *securityAdmissionProbe) UnblockIP(ip string) error { p.unblocked = ip; return nil }

func TestSecurityIPBlockOperationsAreAuthenticatedAndAudited(t *testing.T) {
	probe := &securityAdmissionProbe{}
	audits := 0
	handler := NewOperationsHandler(OperationsDependencies{
		SecurityAdmission: probe,
		Authenticated:     func(next http.HandlerFunc) http.HandlerFunc { return next },
		Principal:         func(*http.Request) principalmodel.Principal { return principalmodel.Principal{} },
		DecodeJSON: func(w http.ResponseWriter, r *http.Request, target any) bool {
			if err := json.NewDecoder(r.Body).Decode(target); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return false
			}
			return true
		},
		WriteJSON: func(w http.ResponseWriter, status int, value any) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("ok"))
		},
		WriteServiceError: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		},
		SecurityAudit: func(_ *http.Request, _ principalmodel.Principal, _ string, _ string, _ map[string]any) { audits++ },
	})
	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)
	request := httptest.NewRequest(http.MethodPost, "/operations/security/ip-blocks", strings.NewReader(`{"ip":"192.0.2.9","duration_seconds":60}`))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || probe.blockedIP != "192.0.2.9" || probe.duration != time.Minute || audits != 1 {
		t.Fatalf("block status=%d ip=%q duration=%s audits=%d", response.Code, probe.blockedIP, probe.duration, audits)
	}
	request = httptest.NewRequest(http.MethodDelete, "/operations/security/ip-blocks", strings.NewReader(`{"ip":"192.0.2.9"}`))
	response = httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != http.StatusOK || probe.unblocked != "192.0.2.9" || audits != 2 {
		t.Fatalf("unblock status=%d ip=%q audits=%d", response.Code, probe.unblocked, audits)
	}
}
