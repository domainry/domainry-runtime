package consumer_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

func TestProjectCatalogIsolation(t *testing.T) {
	dir := t.TempDir()
	const source = `"project.title" = "项目甲"
"component.stock_movement_ledger" = "甲方出入库明细"`
	if err := os.WriteFile(filepath.Join(dir, "zh-CN.toml"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	var previous string
	for _, tc := range []struct{ dir, title, ledger string }{{dir, "项目甲", "甲方出入库明细"}, {"", "", ""}} {
		options := project(t)
		options.ProjectI18nDir = tc.dir
		err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
			buyer := (response{}).request(t, h, "auth/login", "", `{"login":"buyer@example.com","password":"`+password+`"}`, http.StatusOK)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, origin+"/api/discovery/i18n/resources?locale=zh-CN", nil)
			req.Header.Set("Authorization", "Bearer "+buyer.Token)
			req.Header.Set("X-Tenant-ID", buyer.Tenant)
			req.Header.Set("If-None-Match", previous)
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			if res.Code != http.StatusOK {
				t.Fatalf("expected fresh catalog for %q, got HTTP %d", tc.title, res.Code)
			}
			var payload struct {
				Version   string            `json:"catalog_version"`
				Resources map[string]string `json:"resources"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
				return err
			}
			if got := payload.Resources["project.title"]; got != tc.title || payload.Resources["auth.login"] == "" {
				t.Fatalf("unexpected project title %q, want %q, or missing runtime defaults", got, tc.title)
			}
			if got := payload.Resources["component.stock_movement_ledger"]; got != tc.ledger {
				t.Fatalf("unexpected ledger label %q, want %q", got, tc.ledger)
			}
			previous = res.Header().Get("ETag")
			if payload.Version == "" || previous != `"`+payload.Version+`"` {
				t.Fatalf("ETag %q does not identify catalog %q", previous, payload.Version)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
