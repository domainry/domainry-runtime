package tenantprovision

import (
	"os"
	"path/filepath"
	"testing"

	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestRestoredSQLiteLoadsTheOriginalInitialTenant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "acceptance.db")
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	identity, err := store.InstallationIdentity(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	insertTenantAdministrationFixture(t, store.DB(), "tenant-acceptance", "acceptance", "Acceptance", identity, 1790294400000)
	expected, found, err := LoadInstallation(t.Context(), store)
	if err != nil || !found {
		t.Fatalf("initial Tenant not loaded: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(t.TempDir(), "persistent-acceptance.db")
	if err := os.Rename(path, restoredPath); err != nil {
		t.Fatal(err)
	}
	restored, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: restoredPath})
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	observed, found, err := LoadInstallation(t.Context(), restored)
	if err != nil || !found || observed != expected {
		t.Fatalf("restored installation=%+v expected=%+v found=%t error=%v", observed, expected, found, err)
	}
}

func TestExternalInstallationPreservesProjectCapabilities(t *testing.T) {
	ctx := t.Context()
	store, err := database.OpenContext(ctx, config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "external.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	selected := database.RuntimeSchemaCapabilities{Lifecycle: true}
	if err := store.EnsureRuntimeSchemaFor(ctx, selected); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		installation, err := InitializeExternalInstallation(ctx, store, "tenant-primary")
		if err != nil || installation.TenantID != "tenant-primary" {
			t.Fatalf("initialization: %+v %v", installation, err)
		}
		if got := store.RuntimeSchemaCapabilities(); got != selected {
			t.Errorf("installation changed the project capabilities: %+v", got)
		}
		for _, table := range []string{"_workflow_executions", "_automation_runs", "_release_cohorts"} {
			if exists, err := store.RuntimeTableExists(ctx, table); err != nil || exists {
				t.Errorf("unselected table %s exists=%v: %v", table, exists, err)
			}
		}
	}
}

func TestInitializeExternalInstallationUsesConfiguredTenantAuthority(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "external.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	installation, err := InitializeExternalInstallation(t.Context(), store, "tenant-primary")
	if err != nil {
		t.Fatal(err)
	}
	if installation.TenantID != "tenant-primary" {
		t.Fatalf("tenant=%q", installation.TenantID)
	}
	loaded, found, err := LoadInstallation(t.Context(), store)
	if err != nil || !found || loaded.TenantID != installation.TenantID {
		t.Fatalf("loaded=%+v found=%t error=%v", loaded, found, err)
	}
}
