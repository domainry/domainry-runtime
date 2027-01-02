// Copied into an independent module by TestDevelopmentHTTPExternalProject.
// No private Runtime imports, direct table reads or test-only principals.
package consumer_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	audit "github.com/domainry/domainry-audit/module"
	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-foundation/modulehttp"
	identity "github.com/domainry/domainry-identity/module"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	lifecycle "github.com/domainry/domainry-lifecycle/module"
	metadata "github.com/domainry/domainry-metadata/module"
	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
	"github.com/domainry/domainry-runtime/pkg/runtimehost"
)

const (
	password = "Domainry!123"
	origin   = "http://127.0.0.1:8196"
)

func project(t *testing.T) runtimehost.Options {
	t.Helper()
	options := projectWithModel(t, procurement.Model())
	options.ProjectExtensions = procurement.Extensions
	return options
}

func projectWithModel(t *testing.T, source string) runtimehost.Options {
	t.Helper()
	dir := t.TempDir()
	for _, child := range []string{"uploads", "logs"} {
		if err := os.Mkdir(filepath.Join(dir, child), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for k, v := range map[string]string{
		"APP_ENV": "development", "RUNTIME_INSTANCE_ID": "procurement-main", "IDENTITY_AUDIENCE": "domainry-runtime",
		"AUTH_DEFAULT_PASSWORD": password, "AUTH_INITIAL_CREDENTIAL_ROTATION_REQUIRED": "false",
		"DATABASE_DRIVER": "sqlite", "APP_DB_PATH": filepath.Join(dir, "runtime.db"), "DATABASE_MIGRATION_MODE": "apply",
		"DATABASE_URL": "", "DATABASE_DSN": "", "DATABASE_MIGRATION_DSN": "",
		"LOG_DIRECTORY": filepath.Join(dir, "logs"), "LOG_LEVEL": "warn", "TELEMETRY_EXPORTER": "none",
		"LOG_DIAGNOSTIC_ENABLED": "false", "LOG_HTTP_CONTENT": "false", "LOG_SQL_STATEMENT": "false",
		"UPLOAD_DIR": filepath.Join(dir, "uploads"), "HTTP_PUBLIC_ADDR": "127.0.0.1:8196",
		"HTTP_OPS_ADDR": "", "HTTP_MANAGEMENT_ADDR": "", "HTTP_PUBLIC_ORIGINS": origin, "CORS_ALLOWED_ORIGINS": origin,
		"IDENTITY_REDIRECT_URLS": origin + "/auth/callback", "IDENTITY_BROWSER_RETURN_URLS": origin + "/auth/callback",
		"INITIAL_TENANT_CREDENTIAL_FILE": filepath.Join(dir, "initial-admin.json"), "INITIAL_TENANT_CODE": "procurement",
		"INITIAL_TENANT_NAME": "采购验收", "INITIAL_TENANT_FIRST_STORE_CODE": "main", "INITIAL_TENANT_FIRST_STORE_NAME": "采购部",
		"INITIAL_TENANT_ADMIN_LOGIN_ID": "admin@example.com", "INITIAL_TENANT_ADMIN_NAME": "管理员",
	} {
		t.Setenv(k, v)
	}
	model := filepath.Join(dir, "model.json")
	if err := os.WriteFile(model, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	owners := identity.OptionsFromEnvironment()
	owners.AuditFactory = audit.NewFactory(audit.Options{})
	owners.MetadataFactory = metadata.NewFactory()
	return runtimehost.Options{
		Identity: runtimehost.BuildIdentity{RuntimeVersion: "development",
			RuntimeextContractVersion: runtimeext.ContractVersion, ConnectorContractVersion: connector.ContractVersion},
		ModelFile:       model,
		IdentityFactory: identity.NewFactory(owners), AuditFactory: owners.AuditFactory, MetadataFactory: owners.MetadataFactory,
		LifecycleFactory: lifecycle.NewFactory(lifecycle.OptionsFromEnvironment()),
		DevelopmentIdentity: &runtimehost.DevelopmentIdentityOptions{Actors: []runtimehost.DevelopmentIdentityActor{
			{ID: "purchase-buyer", LoginID: "buyer@example.com", Name: "采购员", RoleKey: "buyer", InitialPassword: password},
		}},
	}
}

type response struct {
	Code   string         `json:"code"`
	ID     string         `json:"record_id"`
	Token  string         `json:"access_token"`
	Tenant string         `json:"tenant_id"`
	Role   string         `json:"default_role"`
	Rotate *bool          `json:"must_change_password"`
	Output map[string]any `json:"output"`
	Total  int            `json:"total"`
	Items  []struct {
		ID   string         `json:"record_id"`
		Data map[string]any `json:"data"`
	} `json:"items"`
}

func (auth response) request(t *testing.T, h http.Handler, path, key, payload string, status int) response {
	t.Helper()
	method := http.MethodGet
	if payload != "" {
		method = http.MethodPost
	}
	req := httptest.NewRequestWithContext(t.Context(), method, origin+"/api/"+path, strings.NewReader(payload))
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if auth.Token != "" {
		req.Header.Set("Authorization", "Bearer "+auth.Token)
		req.Header.Set("X-Tenant-ID", auth.Tenant)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out response
	dec := json.NewDecoder(rec.Body)
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || rec.Code != status {
		t.Fatalf("%s: HTTP %d %s, want %d (decode %v)", path, rec.Code, out.Code, status, err)
	}
	return out
}

func (r response) checkDraft(t *testing.T, id string, revision, lines, cents int64) {
	t.Helper()
	if id == "" || r.Output["id"] != id {
		t.Fatalf("expected draft %q, got %v", id, r.Output["id"])
	}
	for field, want := range map[string]int64{"revision": revision, "line_count": lines, "total_cents": cents} {
		if n, ok := recordop.Integer(r.Output[field]); !ok || n != want {
			t.Fatalf("%s: got %v, want %d", field, r.Output[field], want)
		}
	}
}

func TestPurchaseReopen(t *testing.T) {
	options := project(t)
	const open = "records/purchase/actions/purchase.open_draft"
	const draft = `{"data":{"supplier":"Test","lines":[{"sku":"USB","quantity":10,"unit_cents":125}]}}`
	const amend = `{"data":{"revision":1,"changes":{"add":[{"sku":"SSD","quantity":1,"unit_cents":2000}]}}}`
	var id string
	for pass := range 2 {
		err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
			guest := response{}
			guest.request(t, h, open, "anonymous", draft, http.StatusUnauthorized)
			buyer := guest.request(t, h, "auth/login", "", `{"login":"buyer@example.com","password":"`+password+`"}`, http.StatusOK)
			if buyer.Token == "" || buyer.Tenant == "" || buyer.Role != "buyer" || buyer.Rotate == nil || *buyer.Rotate {
				t.Fatal("expected an authenticated buyer without mandatory password rotation")
			}
			result := buyer.request(t, h, open, "create", draft, http.StatusOK)
			if pass == 0 {
				id, _ = result.Output["id"].(string)
			}
			result.checkDraft(t, id, 1, 1, 1250)
			path := "records/purchase/items/" + id + "/actions/purchase.amend_draft"
			buyer.request(t, h, path, "update", amend, http.StatusOK).checkDraft(t, id, 2, 2, 3250)
			if stale := buyer.request(t, h, path, "stale", amend, http.StatusConflict); stale.Code != "purchase.revision_conflict" {
				t.Fatalf("stale revision returned %q", stale.Code)
			}
			rows := buyer.request(t, h, "records/purchase", "", "", http.StatusOK)
			if rows.Total != 1 || len(rows.Items) != 1 || rows.Items[0].ID != id {
				t.Fatal("expected one persisted draft with the original ID")
			}
			row := rows.Items[0].Data
			if row["revision"] != json.Number("2") || row["line_count"] != json.Number("2") || row["total_cents"] != json.Number("3250") {
				t.Fatal("persisted draft does not match the successful amendment")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("host pass %d: %v", pass, err)
		}
	}
}

// Only this consumer limits edits to the first revision. The unmodified
// project above retains its own revision-conflict behavior.
type firstEditOnly struct{ runtimeext.BusinessHandler }

func (h firstEditOnly) Descriptor() runtimeext.HandlerDescriptor {
	d := h.BusinessHandler.Descriptor()
	d.Preconditions = []string{"status == draft", "revision == 1"}
	return d
}

func TestProjectActionCondition(t *testing.T) {
	options := project(t)
	options.ProjectExtensions = func(gateway runtimehost.ConnectorGateway) (runtimeext.ProjectExtensions, error) {
		extensions, err := procurement.Extensions(gateway)
		if err != nil {
			return extensions, err
		}
		for i, handler := range extensions.BusinessHandlers {
			if handler.Descriptor().ActionKey == "purchase.amend_draft" {
				extensions.BusinessHandlers[i] = firstEditOnly{handler}
				return extensions, nil
			}
		}
		return extensions, errors.New("project edit action not found")
	}
	err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(h http.Handler) error {
		buyer := (response{}).request(t, h, "auth/login", "", `{"login":"buyer@example.com","password":"`+password+`"}`, http.StatusOK)
		draft := buyer.request(t, h, "records/purchase/actions/purchase.open_draft", "new",
			`{"data":{"supplier":"Test","lines":[{"sku":"USB","quantity":10,"unit_cents":125}]}}`, http.StatusOK)
		id, _ := draft.Output["id"].(string)
		draft.checkDraft(t, id, 1, 1, 1250)
		path := "records/purchase/items/" + id + "/actions/purchase.amend_draft"
		const edit = `{"data":{"revision":1,"changes":{"add":[{"sku":"SSD","quantity":1,"unit_cents":2000}]}}}`
		for _, extra := range []string{`"approved":true`, `"approval_token":"supplied"`, `"record_id":"other"`, `"expected_version":1`} {
			invalid := strings.Replace(edit, `"revision":1`, `"revision":1,`+extra, 1)
			if denied := buyer.request(t, h, path, "first", invalid, http.StatusBadRequest); denied.Code != "backend.validation.unknown_field" {
				t.Fatalf("unexpected response for %s: %s", extra, denied.Code)
			}
		}
		for range 2 {
			buyer.request(t, h, path, "first", edit, http.StatusOK).checkDraft(t, id, 2, 2, 3250)
		}
		next := `{"data":{"revision":2,"changes":{"add":[{"sku":"RAM","quantity":1,"unit_cents":500}]}}}`
		if denied := buyer.request(t, h, path, "second", next, http.StatusBadRequest); denied.Code != "backend.action.precondition_failed" {
			t.Fatalf("second edit returned %q", denied.Code)
		}
		rows := buyer.request(t, h, "records/purchase", "", "", http.StatusOK)
		if len(rows.Items) != 1 || rows.Items[0].ID != id || rows.Items[0].Data["revision"] != json.Number("2") || rows.Items[0].Data["line_count"] != json.Number("2") || rows.Items[0].Data["total_cents"] != json.Number("3250") {
			t.Fatal("rejected edit changed the original draft")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

type failingLifecycle struct {
	lifecyclesdk.Factory
	closed int
}

type failingBinding struct {
	lifecyclesdk.Binding
	lifecyclesdk.AccountErasureBinding
	owner *failingLifecycle
}

var closeFailure = errors.New("injected lifecycle close error")

func (f *failingLifecycle) OpenModule(ctx context.Context, ref lifecyclesdk.ApplicationRef, host modulehost.Host) (lifecyclesdk.Binding, error) {
	b, err := f.Factory.OpenModule(ctx, ref, host)
	if err != nil {
		return nil, err
	}
	erasure, ok := b.(lifecyclesdk.AccountErasureBinding)
	if !ok {
		return nil, errors.Join(errors.New("missing account erasure binding"), b.Close(ctx))
	}
	return failingBinding{b, erasure, f}, nil
}

func (b failingBinding) Close(ctx context.Context) error {
	b.owner.closed++
	return errors.Join(b.Binding.Close(ctx), closeFailure)
}

func TestHostShutdown(t *testing.T) {
	opts := project(t)
	owner := &failingLifecycle{Factory: opts.LifecycleFactory}
	opts.LifecycleFactory = owner
	callbackFailure := errors.New("exercise failed")
	for _, test := range []struct {
		name        string
		exerciseErr error
		badRoute    bool
	}{
		{name: "success"},
		{name: "callback", exerciseErr: callbackFailure},
		{name: "mount", badRoute: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			before := owner.closed
			options := opts
			if test.badRoute {
				options.ProjectHTTPAdapters = func() []modulehttp.Adapter { return []modulehttp.Adapter{nil} }
			}
			called := false
			err := runtimehost.WithDevelopmentHTTP(t.Context(), options, func(http.Handler) error {
				called = true
				return test.exerciseErr
			})
			if owner.closed != before+1 || !errors.Is(err, closeFailure) || called == test.badRoute {
				t.Fatalf("callback %v, lifecycle closes %d, error %v", called, owner.closed-before, err)
			}
			if test.exerciseErr != nil && !errors.Is(err, test.exerciseErr) {
				t.Fatalf("lost callback error: %v", err)
			}
			if test.badRoute && !strings.Contains(err.Error(), "mount module HTTP adapters") {
				t.Fatalf("lost routing error: %v", err)
			}
		})
	}
}
