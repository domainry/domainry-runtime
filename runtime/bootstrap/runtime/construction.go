package runtime

import (
	agentsdk "github.com/domainry/domainry-agent-sdk"
	auditsdk "github.com/domainry/domainry-audit-sdk"
	connector "github.com/domainry/domainry-connector-sdk"
	dataexchangesdk "github.com/domainry/domainry-data-exchange-sdk"
	deliverysdk "github.com/domainry/domainry-delivery-sdk"
	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/ratelimit"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityprincipal "github.com/domainry/domainry-identity-sdk/authorization/principal"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	knowledgecontract "github.com/domainry/domainry-knowledge-sdk/contract"
	knowledgemodulehost "github.com/domainry/domainry-knowledge-sdk/modulehost"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	notificationsdk "github.com/domainry/domainry-notification-sdk"
	reportsdk "github.com/domainry/domainry-report-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	deploymentapplication "github.com/domainry/domainry-runtime/runtime/application/deployment"
	notificationfacade "github.com/domainry/domainry-runtime/runtime/application/notificationfacade"
	publicresourceapplication "github.com/domainry/domainry-runtime/runtime/application/publicresource"
	uploadapplication "github.com/domainry/domainry-runtime/runtime/application/upload"
	composition "github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	notificationpublication "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/notificationpublication"
	tenantprovision "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
	toolsdk "github.com/domainry/domainry-tools-sdk"
)

type runtimeConstructionInput struct {
	config                   config.Config
	templateID               string
	store                    *persistence.RuntimeStore
	applicationServices      *composition.RuntimeServices
	authorizationActions     func() *actioncontract.Registry
	moduleBindings           runtimeModuleBindingInventory
	identityBinding          identitysdk.Binding
	identityProjection       identitysdk.Projection
	identityPrincipals       identitysdk.PrincipalResolver
	principalCache           identityprincipal.Cache
	integrationMode          integrationsdk.DeploymentMode
	integrationBinding       integrationsdk.Binding
	integrationWorkers       integrationsdk.LocalWorkers
	integrationWakeups       *integrationQueueWakeups
	dataExchangeBinding      dataexchangesdk.Binding
	deliveryBinding          deliverysdk.Binding
	lifecycleBinding         lifecyclesdk.Binding
	fileScanProcessor        *uploadapplication.FileScanProcessor
	blobStore                runtimefile.BlobStore
	publicResources          *publicresourceapplication.Service
	projectModel             projectmodel.RuntimeModel
	schemaCapabilities       persistence.RuntimeSchemaCapabilities
	tenantRolePolicy         tenantprovision.TenantBootstrapRolePolicyEvidence
	recordRepository         recordrepository.RecordRepository
	rateLimiter              ratelimit.Limiter
	notificationHTTP         *notificationfacade.NotificationApplicationService
	notificationBinding      notificationsdk.Binding
	monitoringBinding        monitoringsdk.Binding
	monitoringSources        *runtimeMonitoringSources
	monitoringHost           monitoringmodulehost.Host
	schedulerBinding         schedulersdk.Binding
	agentBinding             agentsdk.Binding
	knowledgeBinding         knowledgemodulehost.ModuleBinding
	knowledgeService         knowledgecontract.Service
	knowledgeRetrieval       knowledgecontract.Knowledge
	auditBinding             auditsdk.Binding
	metadataBinding          metadatasdk.Binding
	reportBinding            reportsdk.Binding
	notificationWorkers      notificationsdk.LocalWorkers
	notificationRelay        *notificationpublication.Relay
	worker                   workerplatform.Dependencies
	projectExtensions        *runtimeext.ProjectExtensionRegistry
	projectHTTP              runtimeengine.HTTPFactory
	conversationToolsFactory toolsdk.ConversationToolFactory
	connectorProviders       *connector.Registry
	releaseIdentity          runtimehttp.RuntimeReleaseIdentity
	releaseCohort            *deploymentapplication.DeploymentRuntimeReleaseCohortApplicationService
	releaseLease             deploymentmodel.RuntimeReleaseCohortLease
	releaseAdmission         *deploymentapplication.RuntimeReleaseAdmission
	releaseIntegrity         *deploymentapplication.RuntimeReleaseIntegrity
}

func constructRuntime(input runtimeConstructionInput) *Runtime {
	return &Runtime{
		cfg:                        input.config,
		templateID:                 input.templateID,
		store:                      input.store,
		records:                    input.applicationServices,
		authorizationActions:       input.authorizationActions,
		moduleBindings:             input.moduleBindings.clone(),
		identityBinding:            input.identityBinding,
		identityProjection:         input.identityProjection,
		identityPrincipals:         input.identityPrincipals,
		principalCache:             input.principalCache,
		integrationMode:            input.integrationMode,
		integrationBinding:         input.integrationBinding,
		integrationWorkers:         input.integrationWorkers,
		integrationWakeups:         input.integrationWakeups,
		dataExchangeBinding:        input.dataExchangeBinding,
		deliveryBinding:            input.deliveryBinding,
		lifecycleBinding:           input.lifecycleBinding,
		fileScanProcessor:          input.fileScanProcessor,
		blobStore:                  input.blobStore,
		publicResources:            input.publicResources,
		projectModel:               input.projectModel,
		schemaCapabilities:         input.schemaCapabilities,
		schemaCapabilitiesSelected: true,
		tenantRolePolicy:           input.tenantRolePolicy,
		recordRepo:                 input.recordRepository,
		rateLimiter:                input.rateLimiter,
		notificationHTTP:           input.notificationHTTP,
		notificationBinding:        input.notificationBinding,
		monitoringBinding:          input.monitoringBinding,
		monitoringSources:          input.monitoringSources,
		monitoringHost:             input.monitoringHost,
		schedulerBinding:           input.schedulerBinding,
		agentBinding:               input.agentBinding,
		knowledgeBinding:           input.knowledgeBinding,
		knowledgeService:           input.knowledgeService,
		knowledgeRetrieval:         input.knowledgeRetrieval,
		auditBinding:               input.auditBinding,
		metadataBinding:            input.metadataBinding,
		reportBinding:              input.reportBinding,
		notificationWorkers:        input.notificationWorkers,
		notificationRelay:          input.notificationRelay,
		worker:                     workerplatform.NormalizeDependencies(input.worker),
		projectExtensions:          input.projectExtensions,
		projectHTTP:                input.projectHTTP,
		conversationToolsFactory:   input.conversationToolsFactory,
		connectorProviders:         input.connectorProviders,
		releaseIdentity:            input.releaseIdentity,
		releaseCohort:              input.releaseCohort,
		releaseLease:               input.releaseLease,
		releaseAdmission:           input.releaseAdmission,
		releaseIntegrity:           input.releaseIntegrity,
	}
}
