package runtime

import (
	"testing"

	"github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	tenantprovision "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestConstructRuntimeMapsProcessState(t *testing.T) {
	handlers := runtimeext.NewProjectExtensionRegistry()
	handlers.Freeze()
	connectors := connector.NewRegistry()
	connectors.Freeze()
	rolePolicy := tenantprovision.TenantBootstrapRolePolicyEvidence{
		RoleCatalogSHA256: "catalog-digest", InitialTenantAdministratorRoleKey: "crm_acceptance_admin",
	}
	runtime := constructRuntime(runtimeConstructionInput{
		config:             config.Config{RuntimeVersion: "test-version"},
		templateID:         "template",
		projectModel:       projectmodel.RuntimeModel{ProjectKey: "project", ContentHash: "model-hash"},
		tenantRolePolicy:   rolePolicy,
		projectExtensions:  handlers,
		connectorProviders: connectors,
	})
	if runtime.cfg.RuntimeVersion != "test-version" || runtime.templateID != "template" {
		t.Fatalf("runtime identity = %#v", runtime)
	}
	if runtime.projectModel.ContentHash != "model-hash" {
		t.Fatalf("runtime project model = %#v", runtime.projectModel)
	}
	if runtime.tenantRolePolicy != rolePolicy {
		t.Fatalf("tenant role policy = %#v", runtime.tenantRolePolicy)
	}
	if runtime.projectExtensions != handlers {
		t.Fatal("runtime did not retain the frozen project extension registry")
	}
	if runtime.connectorProviders != connectors {
		t.Fatal("runtime did not retain the frozen connector provider registry")
	}
}
