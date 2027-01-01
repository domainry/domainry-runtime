package purchase

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
)

func TestDeskRejectsUnregisteredWrites(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, nil)
	for _, path := range []string{
		"/api/records/purchase",
		"/api/records/purchase_line",
		"/api/records/purchase_rule",
		"/api/records/purchase_decision",
		"/api/records/purchase/actions/purchase.open_contract_draft",
		"/api/records/purchase/items/one/actions/purchase.discard_draft",
		"/api/records/purchase/actions/purchase.approve",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if _, pattern := mux.Handler(req); pattern != "" {
			t.Errorf("unexpected POST %s routed to %s", path, pattern)
		}
	}
}

func TestDeskQueryOnlyAcceptsPageControlsAndOwnedFilters(t *testing.T) {
	raw := "page=2&page_size=12&sort=-created_at&filters=" + url.QueryEscape(`{"status":"pending_manager"}`)
	q, ok := deskQuery(domain.OrderObject, raw)
	if !ok || q.number != 2 || q.size != 12 || q.filters["status"] != domain.PendingManager ||
		len(q.sort) != 1 || q.sort[0].Field != "created_at" || q.sort[0].Direction != "desc" {
		t.Fatalf("order filter lost: %+v", q)
	}
	for _, invalid := range []string{"page=0", "page=1&page=2", "page_size=101", "sort=-rule_version", "include=quote",
		"filters=" + url.QueryEscape(`{"status":"draft","tenant_id":"other"}`), "filters=%xx"} {
		if _, ok := deskQuery(domain.OrderObject, invalid); ok {
			t.Errorf("accepted %s", invalid)
		}
	}
	if _, ok := deskQuery(domain.LineObject, raw); ok {
		t.Fatal("caller could change related line filters")
	}
}

func TestDeskWriteNeedsOneKeyAndOneTypedBody(t *testing.T) {
	const valid = `{"data":{"revision":2}}`
	for _, tc := range []struct {
		body string
		keys []string
	}{
		{valid, nil}, {valid, []string{"one", "two"}}, {valid, []string{" "}},
		{valid + valid, []string{"key"}}, {`{"data":null}`, []string{"key"}},
		{`{"data":{"revision":2,"actor":"other"}}`, []string{"key"}},
	} {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		for _, key := range tc.keys {
			r.Header.Add("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		if data, _ := input[revisionInput](w, r); data != nil || w.Code != http.StatusBadRequest {
			t.Fatalf("unexpected write accepted for keys %v, body %s", tc.keys, tc.body)
		}
	}
}

func TestQuoteResponseExcludesUploadReceipt(t *testing.T) {
	record := runtimeengine.Record{ID: "q1", Fields: map[string]any{
		"supplier": "supplier", "document": map[string]any{"file_id": "f1", "scan_receipt": "private"},
	}}
	view, err := project[quoteView](record)
	if err != nil || view.Data.Document.FileID != "f1" {
		t.Fatalf("missing quote file: %v", err)
	}
	body, err := json.Marshal(view)
	if err != nil || strings.Contains(string(body), "scan_receipt") || strings.Contains(string(body), "private") {
		t.Fatal("quote included private scan data")
	}
}
