package config

import (
	"strings"
	"testing"
)

func TestRuntimeValidatesOnlyIdentityApplicationScope(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID", "tenant-a")
	t.Setenv("IDENTITY_TENANT_ID", "tenant-a")
	t.Setenv("IDENTITY_AUDIENCE", "runtime-app")
	cfg := FromEnv()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, removed := range []string{"IDENTITY_MODE", "IDENTITY_ENDPOINT", "IDENTITY_ISSUER", "IDENTITY_SERVICE_ACCESS_TOKEN"} {
		if definition, ok := definitionByName(Definitions(), removed); ok {
			t.Fatalf("SaaS topology configuration leaked into Runtime contract: %#v", definition)
		}
	}

	withoutTenant := cfg
	withoutTenant.IdentityTenantID = ""
	if err := withoutTenant.Validate(); err != nil {
		t.Fatalf("durable installation tenant may be unresolved before database startup: %v", err)
	}
	reserved := cfg
	reserved.IdentityTenantID = "default"
	if err := reserved.Validate(); err == nil || !strings.Contains(err.Error(), "IDENTITY_TENANT_ID") {
		t.Fatalf("reserved tenant error=%v", err)
	}
	reserved = cfg
	reserved.ExternalIdentityInstallationTenantID = "default"
	if err := reserved.Validate(); err == nil || !strings.Contains(err.Error(), "EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID") {
		t.Fatalf("reserved installation tenant error=%v", err)
	}
	withoutAudience := cfg
	withoutAudience.IdentityAudience = ""
	if err := withoutAudience.Validate(); err == nil || !strings.Contains(err.Error(), "IDENTITY_AUDIENCE") {
		t.Fatalf("missing audience error=%v", err)
	}
}
