package composition

import (
	"context"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	agentapplication "github.com/domainry/domainry-runtime/runtime/application/agenthost"
	auditapplication "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	businesscalendarmodel "github.com/domainry/domainry-runtime/runtime/domain/businesscalendar/model"
	recordruntime "github.com/domainry/domainry-runtime/runtime/domain/record/runtime"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

// newRuntimeServicesState allocates state before ordered service initialization.
func newRuntimeServicesState(ctx context.Context, definitions runtimeext.ProjectDefinitions, integrations appschemamodel.IntegrationSchema, deps RuntimeServicesDependencies) *runtimeAssembly {
	dataExchangeProviders := deps.DataExchangeProviders
	if dataExchangeProviders == nil && deps.DataExchange != nil {
		dataExchangeProviders = recordapplication.NewDataExchangeProviders(nil)
	}
	identityProjection := deps.IdentityProjection
	connectorRegistry := newRuntimeConnectorCatalog(integrations)
	auditApplicationService := deps.AuditApplication
	if auditApplicationService == nil {
		auditApplicationService = auditapplication.NewAuditApplicationService(deps.Audit)
	}
	services := &runtimeAssembly{
		schedulerDefinitions:                append([]schedulersdk.Definition(nil), definitions.Schedules...),
		businessCalendars:                   append([]businesscalendarmodel.BusinessCalendarSchema(nil), definitions.BusinessCalendars...),
		productBrandName:                    deps.ProductBrandName,
		runtimeInstanceID:                   deps.RuntimeInstanceID,
		applicationKey:                      deps.ApplicationKey,
		actionRuntimeRevision:               deps.ActionRuntimeRevision,
		actionProjectRevision:               deps.ActionProjectRevision,
		actionMetadataRevision:              deps.ActionMetadataRevision,
		recordRepo:                          deps.Records,
		dataExchange:                        deps.DataExchange,
		dataExchangeProviders:               dataExchangeProviders,
		projectCatalog:                      deps.ProjectCatalog,
		objectQueries:                       deps.ObjectQueries,
		reportSnapshotSources:               deps.ReportSnapshotSources,
		reportExportPrepareReceipts:         deps.ReportExportPrepareReceipts,
		auditRepo:                           deps.Audit,
		publicationRepository:               deps.IntegrationPublication,
		integrationPublicationWorkerRepo:    deps.IntegrationPublicationWorker,
		workerWakeups:                       deps.WorkerWakeups,
		integrationOwnerDelivery:            deps.IntegrationOwnerDelivery,
		integrationOwnerCatalog:             deps.IntegrationOwnerCatalog,
		integrationOwnerManagement:          deps.IntegrationOwnerManagement,
		integrationOwnerOperations:          deps.IntegrationOwnerOperations,
		integrationOwnerAccountReads:        deps.IntegrationOwnerAccountReads,
		integrationOwnerAccountWrites:       deps.IntegrationOwnerAccountWrites,
		workflowWorkerRepo:                  deps.WorkflowWorker,
		workflowDefinitionRepo:              deps.WorkflowDefinitions,
		workflowProcessRepo:                 deps.WorkflowProcesses,
		workflowDecisionRepo:                deps.WorkflowDecisions,
		workflowRouteRepo:                   deps.WorkflowRoutes,
		workflowNotificationCompiler:        deps.WorkflowNotificationCompiler,
		workflowTaskNotificationCommitter:   deps.WorkflowTaskNotificationCommitter,
		projectExtensions:                   deps.ProjectExtensions,
		notificationIntentPublisher:         deps.NotificationIntentPublisher,
		recordNotificationCompiler:          deps.RecordNotificationCompiler,
		reportNotificationCompiler:          deps.ReportNotificationCompiler,
		reportSnapshotNotificationCommitter: deps.ReportSnapshotNotificationCommitter,
		automationNotificationCompiler:      deps.AutomationNotificationCompiler,
		automationNotificationCommitter:     deps.AutomationNotificationCommitter,
		notificationEventPublisher:          deps.NotificationEventPublisher,
		applicationSchemaRepo:               deps.ApplicationSchema,
		metadataDefinitions:                 deps.MetadataDefinitions,
		metadataLocalization:                deps.MetadataLocalization,
		automationWorkerRepo:                deps.AutomationWorker,
		automationExecutionRepo:             deps.AutomationExecutions,
		automationDefinitionRepo:            deps.AutomationDefinitions,
		runtimeStatusRepo:                   deps.RuntimeStatus,
		actionAssuranceStore:                deps.ActionAssurance,
		businessNumberAllocator:             deps.BusinessNumberAllocator,
		connectorRegistry:                   connectorRegistry,
		verifyFileClean:                     deps.VerifyFileClean,
		openVerifiedFile:                    deps.OpenVerifiedFile,
		issueFileDownload:                   deps.IssueFileDownload,
		createDerivedFile:                   deps.CreateDerivedFile,
		ingestUploadedFile:                  deps.IngestUploadedFile,
		inspectUploadedFile:                 deps.InspectUploadedFile,
		validateFileReferences:              deps.ValidateFileReferences,
		tenantAggregateCatalog:              deps.TenantAggregateCatalog,
		tenantActiveResolver:                deps.TenantActiveResolver,
		tenantUsageResolver:                 deps.TenantUsageResolver,
		tenantAggregateRepository:           deps.TenantAggregateRepository,
		prepareOutboxPayload:                deps.PrepareOutboxPayload,
		identityProjection:                  identityProjection,
		identityHandlerDeliveryBinder:       deps.IdentityHandlerDeliveryBinder,
		accountErasures:                     deps.AccountErasures,
		organizationUnitDeliveryBinder:      deps.OrganizationUnitDeliveryBinder,
		tenantIdentityUsageBinder:           deps.TenantIdentityUsageBinder,
		tenantIdentityUsageCursor:           deps.TenantIdentityUsageCursor,
		auditApplicationService:             auditApplicationService,
		auditExportTokenKey:                 append([]byte(nil), deps.AuditExportTokenKey...),
		workerDependencies:                  workerplatform.NormalizeDependencies(deps.Worker),
	}
	if deps.KnowledgeFiles != nil {
		files := knowledgeFileActions{runtimeID: deps.RuntimeInstanceID, store: deps.KnowledgeFiles}
		services.readKnowledgeFile = files.read
		services.bindKnowledgeFile = files.bind
	}
	ensureRecordSchemaSnapshotProvider(services)
	services.ActionExecutionRuntime = actionruntime.NewActionExecutionRuntime(deps.ActionExecutions)
	identityPrincipals := deps.IdentityPrincipals
	services.identityPrincipals = identityPrincipals
	services.agentScheduledTasks = deps.AgentScheduledTasks
	services.agentBusinessEvents = deps.AgentBusinessEvents
	services.agentAuthorizationService = agentapplication.NewAgentAuthorizationApplicationService(agentapplication.AgentAuthorizationDependencies{Principals: identityPrincipals, Schema: services.RecordSchemaSnapshotProvider, Records: runtimeAgentRecordVisibility{records: services}})
	services.agentTaskDispatchService = agentapplication.NewAgentTaskDispatchApplicationService(services.agentAuthorizationService, services.workerDependencies.Clock, services.workerDependencies.IDs)
	services.agentTaskRunner = deps.AgentTaskRunner
	// Agent owns the asynchronous task worker. Runtime keeps only the stable SDK
	// capability used by workflow nodes and no longer claims Agent task rows.
	services.RecordMutationExecutionRuntime = recordruntime.NewRecordMutationExecutionRuntime(deps.RecordExecutions)
	return services
}
