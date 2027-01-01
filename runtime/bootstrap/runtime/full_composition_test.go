package runtime

import (
	"context"
	"errors"
	"testing"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agent "github.com/domainry/domainry-agent/module"
	audit "github.com/domainry/domainry-audit/module"
	connector "github.com/domainry/domainry-connector-sdk"
	dataexchange "github.com/domainry/domainry-data-exchange/module"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identity "github.com/domainry/domainry-identity/module"
	integration "github.com/domainry/domainry-integration/module"
	lifecycle "github.com/domainry/domainry-lifecycle/module"
	metadata "github.com/domainry/domainry-metadata/module"
	monitoring "github.com/domainry/domainry-monitoring/module"
	notification "github.com/domainry/domainry-notification/module"
	report "github.com/domainry/domainry-report/module"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	deployment "github.com/domainry/domainry-runtime/runtime/application/deployment"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
	scheduler "github.com/domainry/domainry-scheduler/module"
	tools "github.com/domainry/domainry-tools/module"
)

// A file field selects Lifecycle. Agent conversations select the embedded
// binding without sending requests to a model or enabling Knowledge.
const compositionProject = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"purchaser"},
 "objects":{"purchase":{"name":"Purchase","fields":{"note":"text","contract":"file"},
 "field_policies":{"contract":{"file":{"max_size_bytes":4096,"allowed_mime_types":["text/plain"]}}}}},
 "roles":{"purchaser":{"name":"Admin","permissions":["purchase.read;all"]}}}`

type offlineCompositionModel struct{}

func (offlineCompositionModel) ConversationModelIdentity() agentsdk.ConversationModelIdentity {
	return agentsdk.ConversationModelIdentity{Provider: "offline", Protocol: "fixture", Model: "unused", Fingerprint: "assembly-v1"}
}
func (offlineCompositionModel) GenerateConversation(context.Context, agentsdk.ConversationModelRequest) (agentsdk.ConversationModelResult, error) {
	panic("composition check attempted model inference")
}
func (offlineCompositionModel) StreamConversationStep(context.Context, agentsdk.ConversationStepRequest, func(agentsdk.ConversationModelEvent) error) (agentsdk.ConversationStepResult, error) {
	panic("composition check attempted model inference")
}

func openCompositionHost(t *testing.T, cfg config.Config) *Runtime {
	t.Helper()
	return openProjectCompositionHost(t, cfg, compositionProject)
}

func openProjectCompositionHost(t *testing.T, cfg config.Config, source string) *Runtime {
	t.Helper()
	defer func() {
		if failure := recover(); failure != nil {
			var cause *identitysdk.Error
			if err, ok := failure.(error); ok && errors.As(err, &cause) && cause.Cause != nil {
				t.Logf("embedded Identity: %T %v", cause.Cause, cause.Cause)
			}
			panic(failure)
		}
	}()
	ctx := t.Context()
	model, err := projectmodel.Decode([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	handlers := runtimeext.NewProjectExtensionRegistry()
	handlers.Freeze()
	providers := connector.NewRegistry()
	providers.Freeze()
	if err := projectvalidation.ValidateComposition(model, handlers, nil); err != nil {
		t.Fatal(err)
	}
	project, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	cfg.RuntimeInstanceID = "composition"
	cfg.WorkerConcurrencyLimit = 4
	cfg.Environment = "development"
	cfg.NotificationTenantID = cfg.IdentityTenantID
	cfg.IntegrationSecretKey = config.DevIntegrationSecret
	cfg.AuditExportTokenKey = config.DevAuditExportTokenKey
	store, err := PrepareProjectDatabase(ctx, cfg, ProjectSchemaCapabilities(project, handlers))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := tenantprovision.InitializeExternalInstallation(ctx, store, cfg.IdentityTenantID); err != nil {
		t.Fatal(err)
	}
	foundation := FoundationModuleFactories{
		Audit: audit.NewFactory(audit.Options{}), Metadata: metadata.NewFactory(), Lifecycle: lifecycle.NewFactory(lifecycle.Options{}),
	}
	owner, err := identity.NewFactory(identity.Options{DatabaseDriver: store.Driver(), AuditFactory: foundation.Audit, MetadataFactory: foundation.Metadata}).OpenWithDatabase(ctx,
		identitysdk.ApplicationRef{TenantID: identitysdk.TenantID(cfg.IdentityTenantID), ApplicationKey: identitysdk.ApplicationKey(cfg.IdentityAudience)},
		identitysdk.DatabaseHandle{Pool: store.DB(), Driver: store.Driver(), Migrations: store, ModuleMigrations: store})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := owner.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	host := NewVerifiedProjectWithAllTopologyFactoriesAndDatabaseOptions(ctx, cfg, handlers, providers, runtimehttp.RuntimeReleaseIdentity{}, deployment.RuntimeReleaseArtifactEvidence{}, owner, foundation,
		notification.NewFactory(notification.Options{}), monitoring.NewFactory(monitoring.Options{}), scheduler.NewFactory(scheduler.Options{}),
		dataexchange.NewFactory(dataexchange.Options{}), integration.NewFactory(integration.Options{}), report.NewFactory(), store, ProjectStartupOptions{ProjectModel: project, ConversationToolsFactory: tools.NewConversationToolFactory()},
		agent.NewFactory(agent.Options{ConversationProvider: offlineCompositionModel{}}))
	t.Cleanup(func() {
		if err := host.CloseContext(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return host
}
