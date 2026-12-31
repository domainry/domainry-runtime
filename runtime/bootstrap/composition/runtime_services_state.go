package composition

import (
	"context"
	"sync"

	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	publicationrepository "github.com/domainry/domainry-runtime/runtime/domain/publication/repository"

	profilebindingmodel "github.com/domainry/domainry-runtime/runtime/domain/profilebinding/model"

	dataexchange "github.com/domainry/domainry-data-exchange-sdk"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	organizationunit "github.com/domainry/domainry-identity-sdk/organizationunit"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	reportsdk "github.com/domainry/domainry-report-sdk"
	reportmodel "github.com/domainry/domainry-report-sdk/model"
	reportmodulehost "github.com/domainry/domainry-report-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionapplication "github.com/domainry/domainry-runtime/runtime/application/action"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	appschemaapplication "github.com/domainry/domainry-runtime/runtime/application/appschema"
	auditapplication "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	auditrepository "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	automationapplication "github.com/domainry/domainry-runtime/runtime/application/automation"
	deploymentbusiness "github.com/domainry/domainry-runtime/runtime/application/deployment"
	dispatchapplication "github.com/domainry/domainry-runtime/runtime/application/dispatch"
	pipelineapplication "github.com/domainry/domainry-runtime/runtime/application/pipeline"
	publicationhandoff "github.com/domainry/domainry-runtime/runtime/application/publicationhandoff"
	readqueryapplication "github.com/domainry/domainry-runtime/runtime/application/readquery"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	recordtimerapplication "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	reportexportapplication "github.com/domainry/domainry-runtime/runtime/application/report/export/application"
	workflowapplication "github.com/domainry/domainry-runtime/runtime/application/workflow"
	actioncontract "github.com/domainry/domainry-runtime/runtime/domain/action/contract"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	appschemarepository "github.com/domainry/domainry-runtime/runtime/domain/appschema/repository"
	automationcontract "github.com/domainry/domainry-runtime/runtime/domain/automation/contract"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	automationrepository "github.com/domainry/domainry-runtime/runtime/domain/automation/repository"
	businesscalendarmodel "github.com/domainry/domainry-runtime/runtime/domain/businesscalendar/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	deploymentrepository "github.com/domainry/domainry-runtime/runtime/domain/deployment/repository"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordservice "github.com/domainry/domainry-runtime/runtime/domain/record/service"
	reportcontract "github.com/domainry/domainry-runtime/runtime/domain/report/contract"
	tenantaggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	reportadapter "github.com/domainry/domainry-runtime/runtime/modulehost/report"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

// runtimeAssembly is the private, constructor-only composition graph.
type runtimeAssembly struct {
	templateID, templateVersion, name, timeZone string
	schemaGeneration                            uint64
	productBrandName                            string
	runtimeInstanceID                           string
	applicationKey                              string
	actionRuntimeRevision                       string
	actionProjectRevision                       string
	actionMetadataRevision                      string
	schema                                      map[string]definitionmodel.ObjectSchema
	actions                                     map[string]definitionmodel.ActionSchema
	workflows                                   map[string]definitionmodel.WorkflowSchema
	businessCalendars                           []businesscalendarmodel.BusinessCalendarSchema
	schedulerDefinitions                        []schedulersdk.Definition
	automationRules                             map[string]automationmodel.AutomationRuleSchema
	dictionaries                                []appschemamodel.DictionarySchema
	integrations                                connectormodel.IntegrationSchema
	reports                                     []reportmodel.ReportSchema
	reportObjects                               map[string]struct{}
	skills                                      []agentsdk.SkillSchema
	agents                                      []agentsdk.AgentSchema
	agentTasks                                  []agentsdk.AgentTaskDefinition
	agentEntrypoints                            []agentsdk.AgentEntrypointAssignment
	agentServicePrincipals                      []agentsdk.AgentServicePrincipalBinding
	identityProfileExtensions                   []profilebindingmodel.Binding
	projectExtensions                           *runtimeext.ProjectExtensionRegistry
	recordRepo                                  recordrepository.RecordRepository
	dataExchange                                dataexchange.Binding
	dataExchangeProviders                       *recordapplication.DataExchangeProviders
	objectQueries                               objectquerycontract.Executor
	reportSnapshotSources                       reportcontract.ReportSnapshotSourceVersionReader
	reportExportPrepareReceipts                 reportcontract.ReportExportPrepareReceiptStore
	auditRepo                                   auditrepository.AuditRepository
	auditApplicationService                     *auditapplication.AuditApplicationService
	auditExportTokenKey                         []byte
	schemaService                               *appschemaapplication.ApplicationSchemaQueryApplicationService
	actionService                               *actionapplication.ActionApplicationService
	runtimeStatusService                        *deploymentbusiness.DeploymentRuntimeStatusApplicationService
	*recordservice.RecordQueryPolicyDomainService
	*RecordSchemaSnapshotProvider
	*pipelineapplication.PipelineApplicationService
	*recordservice.RecordValidationDomainService
	recordStateMachineEffects *recordapplication.RecordStateMachineEffectApplicationService
	*actionapplication.ActionPreconditionApplicationService
	recordApplicationService    *recordapplication.RecordApplicationService
	readQueryApplicationService *readqueryapplication.ApplicationService
	*recordservice.RecordDomainService
	recordRuntimeState
	*actionruntime.ActionExecutionRuntime
	publicationHandoffService           *publicationhandoff.PublicationHandoffApplicationService
	integrationPublicationWorkerRepo    publicationrepository.WorkerRepository
	workerWakeups                       *workerplatform.WakeupBroker
	publicationRepository               publicationrepository.Repository
	integrationOwnerDelivery            integrationsdk.Delivery
	integrationOwnerCatalog             integrationsdk.Catalog
	integrationOwnerManagement          integrationsdk.Management
	integrationOwnerOperations          integrationsdk.Operations
	integrationOwnerAccountReads        integrationsdk.ConnectionAccountReads
	integrationOwnerAccountWrites       integrationsdk.ConnectionAccountWrites
	workflowWorkerRepo                  workflowcontract.WorkflowWorkerStore
	workflowApplicationService          *workflowapplication.WorkflowApplicationService
	applicationSchemaService            *appschemaapplication.ApplicationSchemaApplicationService
	automationApplicationService        *automationapplication.AutomationApplicationService
	workflowDecisionRepo                workflowcontract.WorkflowDecisionStore
	workflowRouteRepo                   workflowcontract.WorkflowRouteStore
	workflowDefinitionRepo              workflowcontract.WorkflowDefinitionStore
	workflowProcessRepo                 workflowcontract.WorkflowProcessStore
	workflowNotificationCompiler        func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	workflowTaskNotificationCommitter   workflowapplication.WorkflowTaskNotificationCommitter
	notificationIntentPublisher         func(context.Context, notificationmodel.NotificationIntent) error
	recordNotificationCompiler          func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	reportNotificationCompiler          func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	reportSnapshotNotificationCommitter ReportSnapshotNotificationCommitter
	automationNotificationCompiler      func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	automationNotificationCommitter     automationapplication.AutomationExecutionNotificationCommitter
	notificationEventPublisher          func(context.Context, notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, bool, error)
	applicationSchemaRepo               appschemarepository.ApplicationSchemaRepository
	metadataDefinitions                 metadatasdk.Definitions
	metadataLocalization                metadatasdk.Localization
	automationWorkerRepo                automationcontract.AutomationWorkerStore
	automationExecutionRepo             automationrepository.AutomationExecutionRepository
	automationDefinitionRepo            automationcontract.AutomationRuleDefinitionStore
	runtimeStatusRepo                   deploymentrepository.DeploymentRuntimeStatusRepository
	identityProjection                  identitysdk.Projection
	identityHandlerDeliveryBinder       identitysdk.HandlerDeliveryUnitOfWorkBinder
	accountErasures                     lifecyclecontract.AccountErasures
	organizationUnitDeliveryBinder      organizationunit.UnitOfWorkBinder
	tenantIdentityUsageBinder           identitysdk.TenantIdentityUsageUnitOfWorkBinder
	tenantIdentityUsageCursor           actionapplication.TenantIdentityUsageCursorCodec
	actionAssuranceStore                actioncontract.ActionAssuranceStore
	businessNumberAllocator             func(context.Context, runtimeext.BusinessNumberAllocation) (runtimeext.BusinessNumberResult, error)
	workflowProcesses                   *workflowapplication.WorkflowProcessEngine
	connectorRegistry                   *runtimeConnectorCatalog
	verifyFileClean                     func(context.Context, string, runtimeext.FileVerificationRequest) (runtimeext.FileVerificationEvidence, error)
	openVerifiedFile                    func(context.Context, string, runtimeext.VerifiedFileRequest) (runtimeext.VerifiedFile, error)
	issueFileDownload                   func(context.Context, string, runtimeext.Principal, runtimeext.FileDownloadRequest) (runtimeext.FileDownloadTicket, error)
	createDerivedFile                   func(context.Context, string, principalmodel.Principal, runtimeext.DerivedFileRequest, recordmodel.RecordFileFieldPolicy) (runtimeext.DerivedFileEvidence, error)
	ingestUploadedFile                  func(context.Context, string, principalmodel.Principal, runtimeext.UploadedFileRequest, recordmodel.RecordFileFieldPolicy) (runtimeext.FileVerificationEvidence, error)
	inspectUploadedFile                 func(context.Context, string, principalmodel.Principal, runtimeext.UploadedFileInspection) (runtimeext.FileVerificationEvidence, error)
	readKnowledgeFile                   func(context.Context, string, runtimeext.Principal, runtimeext.KnowledgeFileReadRequest) (runtimeext.KnowledgeFileEvidence, error)
	bindKnowledgeFile                   func(context.Context, string, runtimeext.Principal, runtimeext.KnowledgeFileBindingRequest) error
	validateFileReferences              func(context.Context, definitionmodel.ObjectSchema, map[string]any, principalmodel.Principal) error
	tenantAggregateCatalog              tenantaggregatecontract.Catalog
	tenantActiveResolver                tenantaggregatecontract.ActiveResolver
	tenantUsageResolver                 tenantaggregatecontract.UsageResolver
	tenantAggregateRepository           tenantaggregatecontract.Repository
	prepareOutboxPayload                publicationhandoff.PayloadPreparer
	reportExportsService                *reportexportapplication.ReportExportApplicationService
	reportApplication                   reportsdk.ApplicationBinding
	reportModuleQueryHost               *reportadapter.ReportModuleQueryHost
	reportModuleSnapshotHost            reportmodulehost.SnapshotTerminalCommitter
	reportModuleExportHost              reportmodulehost.ExportGateway
	targetExecutionService              *dispatchapplication.TargetExecutionApplicationService
	schedulerDefinitionSource           schedulerDefinitionSourceAdapter
	recordTimerService                  *recordtimerapplication.RecordTimerApplicationService
	agentAuthorizationService           *agentapplication.AgentAuthorizationApplicationService
	agentTaskDispatchService            *agentapplication.AgentTaskDispatchApplicationService
	agentTaskRunner                     agentsdk.TaskRunner
	identityPrincipals                  identitysdk.PrincipalResolver
	agentScheduledTasks                 agentsdk.ScheduledConversationTaskService
	agentBusinessEvents                 agentsdk.BusinessEventConversationTaskService
	mu                                  sync.RWMutex // guards concurrent schema reads vs. hot-reload writes
	workerDependencies                  workerplatform.Dependencies
}
