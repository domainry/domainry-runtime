package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	purchasehttp "github.com/domainry/domainry-runtime/examples/procurement/internal/httpapi/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

const reviewOrigin = "http://127.0.0.1:8196"

// Exercise the same project-owned routes as a generated application. The
// standalone demo uses Runtime's records router, which has its own receipts.
func projectReviewOptions(t *testing.T, root string) runtimehost.Options {
	t.Helper()
	const password = "Domainry!123"
	for _, dir := range []string{"uploads", "logs"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{
		"APP_ENV": "development", "RUNTIME_INSTANCE_ID": "procurement-main", "IDENTITY_AUDIENCE": "domainry-runtime",
		"DATABASE_DRIVER": "sqlite", "APP_DB_PATH": filepath.Join(root, "runtime.db"), "DATABASE_MIGRATION_MODE": "apply",
		"DATABASE_URL": "", "DATABASE_DSN": "", "DATABASE_MIGRATION_DSN": "",
		"AUTH_DEFAULT_PASSWORD": password, "AUTH_INITIAL_CREDENTIAL_ROTATION_REQUIRED": "false",
		"LOG_DIRECTORY": filepath.Join(root, "logs"), "LOG_LEVEL": "warn", "TELEMETRY_EXPORTER": "none",
		"UPLOAD_DIR": filepath.Join(root, "uploads"), "HTTP_PUBLIC_ADDR": "127.0.0.1:8196",
		"HTTP_MANAGEMENT_ADDR": "", "HTTP_OPS_ADDR": "", "HTTP_PUBLIC_ORIGINS": reviewOrigin, "CORS_ALLOWED_ORIGINS": reviewOrigin,
		"IDENTITY_REDIRECT_URLS": reviewOrigin + "/auth/callback", "IDENTITY_BROWSER_RETURN_URLS": reviewOrigin + "/auth/callback",
		"INITIAL_TENANT_CREDENTIAL_FILE": filepath.Join(root, "initial-admin.json"), "INITIAL_TENANT_CODE": "procurement",
		"INITIAL_TENANT_NAME": "采购验收", "INITIAL_TENANT_FIRST_STORE_CODE": "main", "INITIAL_TENANT_FIRST_STORE_NAME": "采购部",
		"INITIAL_TENANT_ADMIN_LOGIN_ID": "admin@example.com", "INITIAL_TENANT_ADMIN_NAME": "管理员",
	} {
		t.Setenv(name, value)
	}
	opts := localOptions(password, "../../model.json", false)
	opts.ProjectHTTP = func(engine runtimeengine.Engine) http.Handler {
		mux := http.NewServeMux()
		purchasehttp.Mount(mux, engine)
		return mux
	}
	return opts
}

type projectSession struct {
	host   http.Handler
	Token  string `json:"access_token"`
	Tenant string `json:"tenant_id"`
}

func (s projectSession) send(t *testing.T, path, key, data string, want int) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	if data != "" {
		method = http.MethodPost
	}
	req := httptest.NewRequestWithContext(t.Context(), method, reviewOrigin+"/api/"+path, strings.NewReader(data))
	req.Header.Set("Accept", "application/json")
	if data != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
		req.Header.Set("X-Tenant-ID", s.Tenant)
	}
	w := httptest.NewRecorder()
	s.host.ServeHTTP(w, req)
	if w.Code != want {
		var failure struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &failure)
		t.Fatalf("%s HTTP %d %s, want %d", path, w.Code, failure.Code, want)
	}
	return w
}

func projectLogin(t *testing.T, h http.Handler, login string) projectSession {
	t.Helper()
	s := projectSession{host: h}
	res := s.send(t, "auth/login", "", `{"login":"`+login+`@example.com","password":"Domainry!123"}`, 200)
	if json.Unmarshal(res.Body.Bytes(), &s) != nil || s.Token == "" || s.Tenant == "" {
		t.Fatal("expected a project login")
	}
	return s
}

func TestProjectPurchaseReplay(t *testing.T) {
	const open = "records/purchase/actions/purchase.open_draft"
	const draft = `{"data":{"supplier":"星河办公用品","lines":[{"sku":"USB","quantity":2,"unit_cents":150},{"sku":"SSD","quantity":1,"unit_cents":499700}]}}`
	const publish = "records/purchase/actions/purchase.publish_rule"
	const rule = `{"data":{"expected_version":0,"limit_cents":500000}}`
	root := t.TempDir()
	var id string
	for pass := range 2 {
		err := runtimehost.WithDevelopmentHTTP(t.Context(), projectReviewOptions(t, root), func(h http.Handler) error {
			rules := projectLogin(t, h, "rules")
			buyer := projectLogin(t, h, "buyer")
			reviewer := projectLogin(t, h, "reviewer")
			check := func(s projectSession, path, key, body string) string {
				t.Helper()
				res := s.send(t, path, key, body, 200)
				got := res.Header().Get("Idempotency-Replayed")
				if pass == 0 && got != "" || pass == 1 && got != "true" {
					t.Errorf("%s pass %d: Idempotency-Replayed = %q", path, pass, got)
				}
				var receipt struct{ Output struct{ ID string } }
				if err := json.Unmarshal(res.Body.Bytes(), &receipt); err != nil {
					t.Fatal(err)
				}
				return receipt.Output.ID
			}
			check(rules, publish, "publish", rule)
			got := check(buyer, open, "open", draft)
			if got == "" || pass != 0 && got != id {
				t.Fatal("replay returned a different order")
			}
			id = got
			action := "records/purchase/items/" + id + "/actions/purchase."
			check(buyer, action+"submit", "submit", `{"data":{"revision":1}}`)
			check(reviewer, action+"review", "review", `{"data":{"revision":2}}`)
			checkPurchaseNames(t, buyer, id)
			for path, want := range map[string]int{"purchase": 1, "purchase_line": 2, "purchase_decision": 2, "purchase_rule": 1} {
				res := buyer.send(t, "records/"+path, "", "", 200)
				var rows struct{ Total int }
				if json.Unmarshal(res.Body.Bytes(), &rows) != nil || rows.Total != want {
					t.Fatalf("%s: got %d rows, want %d", path, rows.Total, want)
				}
			}
			conflict := buyer.send(t, open, "open", strings.Replace(draft, "499700", "499701", 1), 409)
			if conflict.Header().Get("Idempotency-Replayed") != "" {
				t.Fatal("changed input reported as a replay")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func checkPurchaseNames(t *testing.T, s projectSession, id string) {
	t.Helper()
	type participant struct {
		ID   string `json:"create_by"`
		Name string `json:"create_by_name"`
	}
	path := "records/purchase/items/" + id
	var order participant
	if json.Unmarshal(s.send(t, path, "", "", 200).Body.Bytes(), &order) != nil ||
		order != (participant{"purchase-buyer", "林晓"}) {
		t.Fatalf("missing applicant display: %+v", order)
	}
	var history struct{ Items []participant }
	if json.Unmarshal(s.send(t, path+"/related/purchase_decision", "", "", 200).Body.Bytes(), &history) != nil || len(history.Items) != 2 {
		t.Fatal("expected two decisions")
	}
	want := map[string]string{"purchase-buyer": "林晓", "purchase-reviewer": "陈默"}
	for _, actor := range history.Items {
		if actor.Name == "" || want[actor.ID] != actor.Name {
			t.Fatalf("unexpected decision display: %+v", actor)
		}
		delete(want, actor.ID)
	}
}

func TestProjectRuleReceiptAfterRepublication(t *testing.T) {
	err := runtimehost.WithDevelopmentHTTP(t.Context(), projectReviewOptions(t, t.TempDir()), func(h http.Handler) error {
		admin := projectLogin(t, h, "rules")
		buyer := projectLogin(t, h, "buyer")
		viewer := projectLogin(t, h, "viewer")
		const publish = "records/purchase/actions/purchase.publish_rule"
		const first = `{"data":{"expected_version":0,"limit_cents":500000}}`
		admin.send(t, publish, "first", first, 200)
		for version := 1; version <= 10; version++ {
			body := fmt.Sprintf(`{"data":{"expected_version":%d,"limit_cents":%d}}`, version, 500000+version)
			admin.send(t, publish, fmt.Sprintf("next-%d", version), body, 200)
		}
		type rule struct {
			Version int64 `json:"rule_version"`
			Limit   int64 `json:"limit_cents"`
		}
		res := admin.send(t, publish, "first", first, 200)
		var receipt struct{ Output rule }
		if res.Header().Get("Idempotency-Replayed") != "true" || json.Unmarshal(res.Body.Bytes(), &receipt) != nil ||
			receipt.Output != (rule{Version: 1, Limit: 500000}) {
			t.Fatal("republishing changed the original receipt")
		}
		query := "records/purchase_rule?filters=" + url.QueryEscape(`{"rule_version":1}`)
		for _, actor := range []projectSession{admin, buyer} {
			var page struct {
				Items []struct{ Data rule }
				Total int
			}
			res := actor.send(t, query, "", "", 200)
			if json.Unmarshal(res.Body.Bytes(), &page) != nil || page.Total != 1 ||
				len(page.Items) != 1 || page.Items[0].Data != receipt.Output {
				t.Fatal("expected only the published rule bound to the old receipt")
			}
		}
		viewer.send(t, query, "", "", 403)
		buyer.send(t, "records/purchase_rule?filters="+url.QueryEscape(`{"rule_version":1,"limit_cents":500000}`), "", "", 400)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestProjectAmendDraft(t *testing.T) {
	err := runtimehost.WithDevelopmentHTTP(t.Context(), projectReviewOptions(t, t.TempDir()), func(h http.Handler) error {
		buyer := projectLogin(t, h, "buyer")
		viewer := projectLogin(t, h, "viewer")
		rules := projectLogin(t, h, "rules")
		rules.send(t, "records/purchase/actions/purchase.publish_rule", "rule",
			`{"data":{"expected_version":0,"limit_cents":500000}}`, 200)
		const open = "records/purchase/actions/purchase.open_draft"
		const draft = `{"data":{"supplier":"办公用品","lines":[{"sku":"USB","quantity":2,"unit_cents":150},{"sku":"SSD","quantity":1,"unit_cents":499700}]}}`
		type result struct {
			Output struct {
				ID         string
				Status     string
				Revision   int
				TotalCents int      `json:"total_cents"`
				AddedIDs   []string `json:"added_ids"`
			}
		}
		var created, amended, replay, decision result
		if json.Unmarshal(buyer.send(t, open, "create", draft, 200).Body.Bytes(), &created) != nil ||
			created.Output.ID == "" || len(created.Output.AddedIDs) != 2 {
			t.Fatal("missing draft or line identities")
		}
		path := "records/purchase/items/" + created.Output.ID
		edit := path + "/actions/purchase.amend_draft"
		usb, ssd := created.Output.AddedIDs[0], created.Output.AddedIDs[1]
		body := fmt.Sprintf(`{"data":{"revision":1,"changes":{
			"replace":[{"id":%q,"item":{"sku":"USB","quantity":3,"unit_cents":150}}],
			"remove":[%q],"add":[{"sku":"CPU","quantity":1,"unit_cents":499551}]}}}`, usb, ssd)
		refuse := func(s projectSession, key, input string, status int, code string) {
			t.Helper()
			w := s.send(t, edit, key, input, status)
			var failure struct{ Code string }
			if json.Unmarshal(w.Body.Bytes(), &failure) != nil || failure.Code != code || w.Header().Get("Idempotency-Replayed") != "" {
				t.Fatalf("expected %s, got %s", code, failure.Code)
			}
		}
		refuse(viewer, "viewer", body, 403, "auth.permission_denied")
		refuse(buyer, "forged", strings.Replace(body, `"revision":1`, `"revision":1,"total_cents":1`, 1), 400, "purchase.invalid_request")
		refuse(buyer, "wrong-line", strings.Replace(body, ssd, "not-on-this-order", 1), 400, "purchase.invalid_line_reference")
		res := buyer.send(t, edit, "amend", body, 200)
		if json.Unmarshal(res.Body.Bytes(), &amended) != nil || res.Header().Get("Idempotency-Replayed") != "" ||
			amended.Output.ID != created.Output.ID || amended.Output.Revision != 2 ||
			amended.Output.TotalCents != 500001 || len(amended.Output.AddedIDs) != 1 {
			t.Fatal("expected one edit on the original order at 5000.01")
		}
		again := buyer.send(t, edit, "amend", body, 200)
		if json.Unmarshal(again.Body.Bytes(), &replay) != nil || again.Header().Get("Idempotency-Replayed") != "true" ||
			replay.Output.Revision != 2 || len(replay.Output.AddedIDs) != 1 || replay.Output.AddedIDs[0] != amended.Output.AddedIDs[0] {
			t.Fatal("the original edit did not replay")
		}
		refuse(buyer, "stale", body, 409, "purchase.revision_conflict")
		var lines struct {
			Items []struct {
				ID   string `json:"record_id"`
				Data struct {
					SKU      string
					Quantity int
				}
			}
		}
		if json.Unmarshal(buyer.send(t, path+"/related/purchase_line", "", "", 200).Body.Bytes(), &lines) != nil || len(lines.Items) != 2 {
			t.Fatal("expected two lines after retry")
		}
		want := map[string]string{usb: "USB/3", amended.Output.AddedIDs[0]: "CPU/1"}
		for _, row := range lines.Items {
			if want[row.ID] != fmt.Sprintf("%s/%d", row.Data.SKU, row.Data.Quantity) {
				t.Fatal("wrong line identity or quantity")
			}
			delete(want, row.ID)
		}
		submitted := buyer.send(t, path+"/actions/purchase.submit", "submit", `{"data":{"revision":2}}`, 200)
		if json.Unmarshal(submitted.Body.Bytes(), &decision) != nil || decision.Output.Status != "pending_manager" {
			t.Fatal("approval ignored the updated total")
		}
		refuse(buyer, "submitted", strings.Replace(body, `"revision":1`, `"revision":3`, 1), 409, "purchase.not_draft")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
