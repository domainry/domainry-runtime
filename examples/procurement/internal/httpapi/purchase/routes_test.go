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
		"/api/records/purchase/actions/purchase.amend_draft",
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

func TestRuleLookupOnlyAcceptsOnePublishedVersion(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int64
	}{
		{`{"rule_version":2}`, 2},
		{`{"rule_version":9007199254740991}`, domain.MaxInteger},
		{`{"rule_version":9007199254740992}`, 0},
		{`{"rule_version":1.1}`, 0},
		{`{"rule_version":-1}`, 0},
		{`{"rule_version":0}`, 0},
		{`{"rule_version":"2"}`, 0},
		{`{"rule_version":1,"rule_version":2}`, 0},
		{`{"rule_version":1}{}`, 0},
		{`{"rule_version":1`, 0},
		{`{"rule_version":2,"tenant_id":"other"}`, 0},
		{`{"published_by":"someone"}`, 0},
	} {
		query := "filters=" + url.QueryEscape(tc.raw)
		got, ok := deskQuery(domain.RuleObject, query)
		if ok != (tc.want > 0) || ok && (len(got.filters) != 1 || got.filters["rule_version"] != tc.want) {
			t.Errorf("rule filter %s: %+v, accepted=%t", tc.raw, got.filters, ok)
		}
		for _, object := range []string{domain.OrderObject, domain.DecisionObject, domain.LineObject} {
			if _, ok := deskQuery(object, query); ok {
				t.Errorf("rule filter accepted for %s", object)
			}
		}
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

func TestCreatorNameRequiresVisibleMatchingParticipant(t *testing.T) {
	record := runtimeengine.Record{
		ID: "p1", CreatedByID: "buyer", CreatedByName: "林晓", OwnerUserID: "manager", OwnerUserName: "周岚",
		Fields: map[string]any{"applicant": "manager", "create_by_name": "伪造姓名"},
	}
	for _, applicant := range []string{"manager", ""} {
		record.Fields["applicant"] = applicant
		view, err := project[orderView](record)
		if err != nil || view.CreateBy != "" || view.CreateByName != "" {
			t.Fatalf("exposed a different or hidden creator: %+v, %v", view, err)
		}
	}
	record.Fields["applicant"] = "buyer"
	view, err := project[orderView](record)
	if err != nil || view.CreateBy != "buyer" || view.CreateByName != "林晓" {
		t.Fatalf("expected the authenticated creator projection: %+v, %v", view, err)
	}
	quote, err := project[quoteView](record)
	if err != nil || quote.CreateBy != "" || quote.CreateByName != "" {
		t.Fatalf("quote must not expose its creator: %+v, %v", quote, err)
	}
}
