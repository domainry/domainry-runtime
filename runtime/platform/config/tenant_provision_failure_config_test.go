package config

import (
	"strings"
	"testing"
)

func TestTenantProvisionFailurePointIsStartupOnlyAndEnvironmentGated(t *testing.T) {
	t.Setenv("TENANT_PROVISION_FAILURE_POINT", "")
	cfg := FromEnv()
	cfg.Environment = "development"
	cfg.TenantProvisionFailurePoint = "after_credential"
	if err := cfg.validateTenantProvisionFailurePoint(); err != nil {
		t.Fatalf("development rejected failure injection: %v", err)
	}
	for _, environment := range []string{"production", "prod", "stage", "test", "acceptance", "demo", "dev", "online"} {
		cfg := FromEnv()
		cfg.Environment = environment
		cfg.TenantProvisionFailurePoint = "after_tenant"
		if err := cfg.validateTenantProvisionFailurePoint(); err == nil || !strings.Contains(err.Error(), "APP_ENV is development") {
			t.Fatalf("%s failure injection gate error=%v", environment, err)
		}
	}
}

func TestTenantProvisionFailurePointValidatesClosedPointCatalog(t *testing.T) {
	t.Setenv("TENANT_PROVISION_FAILURE_POINT", "")
	valid := []string{
		"after_tenant", "after_identity_user", "after_identity_role",
		"after_role_assignment", "after_credential", "after_tenant_configuration",
		"after_application_bootstrap_record:store_config", "after_application_bootstrap", "after_receipt",
	}
	for _, point := range valid {
		cfg := FromEnv()
		cfg.Environment, cfg.TenantProvisionFailurePoint = "development", point
		if err := cfg.validateTenantProvisionFailurePoint(); err != nil {
			t.Fatalf("point %q rejected: %v", point, err)
		}
	}
	for _, point := range []string{"tenant", "after_identity", "after_application_bootstrap_record:", "after_application_bootstrap_record:../store", "after_commit", "after_receipt:any"} {
		cfg := FromEnv()
		cfg.Environment, cfg.TenantProvisionFailurePoint = "development", point
		if err := cfg.validateTenantProvisionFailurePoint(); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("point %q error=%v", point, err)
		}
	}
}

func TestTenantProvisionFailurePointRejectsNonEnvironmentConfigurationSources(t *testing.T) {
	t.Setenv("TENANT_PROVISION_FAILURE_POINT", "")
	for _, source := range []string{"project-configuration", "configuration-file", "secret-file", "remote-configuration"} {
		_, _, err := LoadContract(Source{Name: source, Priority: 100, Values: map[string]string{"TENANT_PROVISION_FAILURE_POINT": "after_tenant"}})
		if err == nil || !strings.Contains(err.Error(), "process-environment-only") {
			t.Fatalf("source %q error=%v", source, err)
		}
	}
	configured, snapshot, err := LoadContract(Source{Name: "environment", Priority: 300, Values: map[string]string{
		"APP_ENV": "development", "TENANT_PROVISION_FAILURE_POINT": "after_receipt",
	}})
	if err != nil || configured.TenantProvisionFailurePoint != "after_receipt" || snapshot.Entries["TENANT_PROVISION_FAILURE_POINT"].Source != "environment" {
		t.Fatalf("environment startup configuration cfg=%#v snapshot=%#v err=%v", configured, snapshot.Entries["TENANT_PROVISION_FAILURE_POINT"], err)
	}
}
