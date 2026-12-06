package runtime

import (
	"context"
	"sync"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	auditsdk "github.com/domainry/domainry-audit-sdk"
	dataexchangesdk "github.com/domainry/domainry-data-exchange-sdk"
	deliverysdk "github.com/domainry/domainry-delivery-sdk"

	connector "github.com/domainry/domainry-connector-sdk"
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
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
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

// Runtime owns the process-level composition and lifecycle.
type Runtime struct {
	cfg                        config.Config
	templateID                 string
	store                      *persistence.RuntimeStore
	borrowedStore              bool
	records                    *composition.RuntimeServices
	authorizationActions       func() *actioncontract.Registry
	moduleBindings             runtimeModuleBindingInventory
	identityBinding            identitysdk.Binding
	identityProjection         identitysdk.Projection
	identityPrincipals         identitysdk.PrincipalResolver
	principalCache             identityprincipal.Cache
	integrationMode            integrationsdk.DeploymentMode
	integrationBinding         integrationsdk.Binding
	integrationWorkers         integrationsdk.LocalWorkers
	integrationWakeupsOnce     sync.Once
	integrationWakeups         *integrationQueueWakeups
	dataExchangeBinding        dataexchangesdk.Binding
	deliveryBinding            deliverysdk.Binding
	lifecycleBinding           lifecyclesdk.Binding
	fileScanProcessor          *uploadapplication.FileScanProcessor
	blobStore                  runtimefile.BlobStore
	publicResources            *publicresourceapplication.Service
	projectModel               projectmodel.RuntimeModel
	schemaCapabilities         persistence.RuntimeSchemaCapabilities
	schemaCapabilitiesSelected bool
	tenantRolePolicy           tenantprovision.TenantBootstrapRolePolicyEvidence
	recordRepo                 recordrepository.RecordRepository
	rateLimiter                ratelimit.Limiter
	notificationHTTP           *notificationfacade.NotificationApplicationService
	notificationBinding        notificationsdk.Binding
	monitoringBinding          monitoringsdk.Binding
	monitoringSources          *runtimeMonitoringSources
	monitoringHost             monitoringmodulehost.Host
	schedulerBinding           schedulersdk.Binding
	agentBinding               agentsdk.Binding
	knowledgeBinding           knowledgemodulehost.ModuleBinding
	knowledgeService           knowledgecontract.Service
	knowledgeRetrieval         knowledgecontract.Knowledge
	auditBinding               auditsdk.Binding
	metadataBinding            metadatasdk.Binding
	reportBinding              reportsdk.Binding
	notificationWorkers        notificationsdk.LocalWorkers
	notificationRelay          *notificationpublication.Relay
	worker                     workerplatform.Dependencies
	api                        *runtimehttp.HTTPRouter
	projectExtensions          *runtimeext.ProjectExtensionRegistry
	projectHTTP                runtimeengine.HTTPFactory
	conversationToolsFactory   toolsdk.ConversationToolFactory
	connectorProviders         *connector.Registry
	releaseIdentity            runtimehttp.RuntimeReleaseIdentity
	releaseCohort              *deploymentapplication.DeploymentRuntimeReleaseCohortApplicationService
	releaseLease               deploymentmodel.RuntimeReleaseCohortLease
	releaseAdmission           *deploymentapplication.RuntimeReleaseAdmission
	releaseWorkersContext      context.Context
	cancelReleaseWorkers       context.CancelFunc
	releaseIntegrity           *deploymentapplication.RuntimeReleaseIntegrity
	releaseMu                  sync.Mutex

	workersMu                     sync.Mutex
	workerCancels                 []context.CancelFunc
	workerDone                    []<-chan struct{}
	workersStarted                bool
	workersClosing                bool
	operationsControlPollInterval time.Duration
	operationsControlMu           sync.Mutex
	operationsControlRefreshedAt  time.Time
	operationsControlSnapshot     map[string]operationsmodel.OperationsControl
	operationsControlSnapshotErr  error
	operationsControlLoader       func(context.Context) ([]operationsmodel.OperationsControl, error)
}

// IntegrationOwnerOperations returns the source-owned Integration execution
// port for runtimehost's generated Connector gateway.
func (r *Runtime) IntegrationOwnerOperations() integrationsdk.Operations {
	if r == nil || r.records == nil {
		return nil
	}
	return r.records.IntegrationOwnerOperations()
}

// IntegrationOwnerAccountReads returns the owner-controlled personal account
// read port used by runtimehost's account-read gateway.
func (r *Runtime) IntegrationOwnerAccountReads() integrationsdk.ConnectionAccountReads {
	if r == nil || r.records == nil {
		return nil
	}
	return r.records.IntegrationOwnerAccountReads()
}

// IntegrationOwnerAccountWrites returns the owner-controlled personal account
// mutation port used by runtimehost's account-write gateway.
func (r *Runtime) IntegrationOwnerAccountWrites() integrationsdk.ConnectionAccountWrites {
	if r == nil || r.records == nil {
		return nil
	}
	return r.records.IntegrationOwnerAccountWrites()
}

// KnowledgeService is the independently composed Knowledge owner used by
// project actions and Knowledge's source-owned HTTP adapter.
func (r *Runtime) KnowledgeService() knowledgecontract.Service {
	if r == nil {
		return nil
	}
	return r.knowledgeService
}

func (r *Runtime) KnowledgeRetrieval() knowledgecontract.Knowledge {
	if r == nil {
		return nil
	}
	return r.knowledgeRetrieval
}

func (r *Runtime) RuntimeInstanceID() string {
	if r == nil {
		return ""
	}
	return r.cfg.RuntimeInstanceID
}

func (a *Runtime) runtimeReleaseLease() deploymentmodel.RuntimeReleaseCohortLease {
	a.releaseMu.Lock()
	defer a.releaseMu.Unlock()
	return a.releaseLease
}

func (a *Runtime) replaceRuntimeReleaseLease(lease deploymentmodel.RuntimeReleaseCohortLease) {
	a.releaseMu.Lock()
	defer a.releaseMu.Unlock()
	a.releaseLease = lease
}
