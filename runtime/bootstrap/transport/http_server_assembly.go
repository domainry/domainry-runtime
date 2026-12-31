package transport

import (
	"context"

	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agentpersistence "github.com/domainry/domainry-agent-sdk/persistence"
	actioncontract "github.com/domainry/domainry-foundation/action"
	"github.com/domainry/domainry-foundation/logging"
	"github.com/domainry/domainry-foundation/modulehttp"
	profilebindingmodel "github.com/domainry/domainry-runtime/runtime/domain/profilebinding/model"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityprincipal "github.com/domainry/domainry-identity-sdk/authorization/principal"
	identityhttpmiddleware "github.com/domainry/domainry-identity-sdk/httpmiddleware"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	lifecyclesdk "github.com/domainry/domainry-lifecycle-sdk"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
	toolsdk "github.com/domainry/domainry-tools-sdk"

	capacityplatform "github.com/domainry/domainry-foundation/capacity"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	appschemaapplication "github.com/domainry/domainry-runtime/runtime/application/appschema"
	operationsapplication "github.com/domainry/domainry-runtime/runtime/application/operations"
	principalapplication "github.com/domainry/domainry-runtime/runtime/application/principal"
	publicationhandoff "github.com/domainry/domainry-runtime/runtime/application/publicationhandoff"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	tenantprovisionapplication "github.com/domainry/domainry-runtime/runtime/application/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/redisdiagnostics"

	"github.com/domainry/domainry-foundation/ratelimit"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	composition "github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	businesseventcontract "github.com/domainry/domainry-runtime/runtime/domain/businessevent/contract"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	businesseventmemory "github.com/domainry/domainry-runtime/runtime/infrastructure/broadcast/memory"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	operationspersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/operations"
	tenantprovisionpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
	notificationhttp "github.com/domainry/domainry-runtime/runtime/transport/http/notifications"
	publicationhandoffhttp "github.com/domainry/domainry-runtime/runtime/transport/http/publicationhandoff"
	tenantprovisionhttp "github.com/domainry/domainry-runtime/runtime/transport/http/tenantprovision"
)

type HTTPServerDependencies struct {
	Config                   config.Config
	Records                  *composition.RuntimeServices
	IdentityBinding          identitysdk.Binding
	PrincipalCache           identityprincipal.Cache
	AuthorizationActions     func() *actioncontract.Registry
	MonitoringBinding        monitoringsdk.Binding
	MonitoringHost           monitoringmodulehost.Host
	SchedulerBinding         schedulersdk.Binding
	Store                    *persistence.RuntimeStore
	IntegrationBinding       integrationsdk.Binding
	AgentRepositories        agentpersistence.Binding
	AgentBinding             agentsdk.Binding
	ConversationToolsFactory toolsdk.ConversationToolFactory
	LifecycleBinding         lifecyclesdk.Binding
	RateLimiter              ratelimit.Limiter
	ProjectModel             projectmodel.RuntimeModel
	SchemaCapabilities       *persistence.RuntimeSchemaCapabilities
	TenantRolePolicy         tenantprovisionpersistence.TenantBootstrapRolePolicyEvidence
	WorkerControl            *workerplatform.Controller
	Clock                    identitysdk.Clock
	RuntimeInstanceID        string
	ReleaseIdentity          runtimehttp.RuntimeReleaseIdentity
	ReleaseAdmission         runtimehttp.RuntimeReleaseAdmissionProvider
	ReleaseIntegrity         runtimehttp.RuntimeReleaseIntegrityProvider
	BusinessEventBackplane   businesseventcontract.Backplane
	ModuleHTTPAdapters       []modulehttp.Adapter
	NotificationInboxActions notificationhttp.NotificationInboxActionResolver
	ProjectExtensions        *runtimeext.ProjectExtensionRegistry
	ProjectHTTP              runtimeengine.HTTPFactory
	KnowledgeSearch          KnowledgeLibrarySearchSource
	BlobStore                runtimefile.BlobStore
}

type httpServerAssembly struct {
	dependencies  HTTPServerDependencies
	server        *runtimehttp.HTTPRouter
	callbacks     runtimehttp.HandlerCallbacks
	handlers      runtimehttp.HTTPRouterHandlers
	recordQueries *recordapplication.RecordApplicationService
	publications  *publicationhandoff.PublicationHandoffApplicationService
	metadata      *appschemaapplication.ApplicationSchemaApplicationService
	operations    *operationsapplication.OperationsApplicationService
	identityHTTP  *identityhttpmiddleware.Middleware
	principals    identitysdk.PrincipalResolver
}

func (a *httpServerAssembly) schemaCapabilities() persistence.RuntimeSchemaCapabilities {
	if a == nil || a.dependencies.SchemaCapabilities == nil {
		return persistence.FullRuntimeSchemaCapabilities()
	}
	return *a.dependencies.SchemaCapabilities
}

func AssembleRuntimeHTTPServer(ctx context.Context, dependencies HTTPServerDependencies) *runtimehttp.HTTPRouter {
	if ctx == nil {
		panic("transport.AssembleRuntimeHTTPServer requires a non-nil construction context")
	}
	records := dependencies.Records
	backplane := dependencies.BusinessEventBackplane
	if backplane == nil {
		backplane = businesseventmemory.NewBusinessEventBackplane(dependencies.Config.BusinessEventReplayLimit, dependencies.Config.BusinessEventSubscriberBuffer)
	}
	recordApplication := records.Applications().Records
	if dependencies.IdentityBinding == nil {
		panic("transport.AssembleRuntimeHTTPServer requires an Identity SDK Binding")
	}
	publications := records.Applications().PublicationHandoff
	resolver, err := identityprincipal.NewAuthenticator(dependencies.IdentityBinding, identityprincipal.Options{
		Clock: dependencies.Clock, MaxCacheTTL: dependencies.Config.EffectivePrincipalCacheTTL(), Cache: dependencies.PrincipalCache,
		OnCacheError: func(err error) {
			redisdiagnostics.ObserveFallback(redisdiagnostics.ComponentPrincipalCache)
			logging.FromContext(ctx).Warn("dependency_call_failed", logging.ErrorFields(err, logging.Failure{Stage: "principal_cache_operation", Dependency: "identity_principal_cache", Retryable: true})...)
		},
	})
	if err != nil {
		panic("assemble Identity SDK principal resolver: " + err.Error())
	}
	identityAuthentication, err := identityhttpmiddleware.New(resolver, identityhttpmiddleware.WithAuthorization(dependencies.IdentityBinding.Authorization()), identityhttpmiddleware.WithBindingCredential(dependencies.IdentityBinding))
	if err != nil {
		panic("assemble Identity SDK HTTP middleware: " + err.Error())
	}
	identityProjection := dependencies.IdentityBinding.Projection()
	identityPrincipals := dependencies.IdentityBinding.Principals()
	if identityProjection == nil || identityPrincipals == nil {
		panic("transport.AssembleRuntimeHTTPServer requires a complete Identity SDK Binding")
	}
	tenantAdministrationStore := tenantprovisionpersistence.NewTenantAdministrationStore(dependencies.Store)
	tenantAdmission := tenantAdmissionForIdentityBinding(dependencies.IdentityBinding, tenantAdministrationStore)
	integrationAuthentication := newIntegrationAPIKeyPrincipalProvider(
		dependencies.IntegrationBinding,
		identityPrincipals,
		dependencies.RateLimiter,
		dependencies.Config.HTTPAPIKeyRateLimitPerMinute,
	)
	var ipBlocklist runtimehttp.SecurityAdmissionController
	if dependencies.Store != nil && dependencies.Store.DB() != nil && dependencies.Store.Engine != nil {
		admission, admissionErr := runtimehttp.NewSQLSecurityAdmission(dependencies.Store.DB(), string(dependencies.Store.Engine.Name()))
		if admissionErr != nil {
			panic("assemble Runtime SQL security admission: " + admissionErr.Error())
		}
		ipBlocklist = admission
	} else {
		// Unit-test compositions without a database still get an explicit
		// emergency control. Production composition always takes the branch above.
		ipBlocklist = runtimehttp.NewExpiringIPBlocklist()
	}
	server := runtimehttp.NewHTTPRouter(runtimehttp.HTTPRouterConfig{
		TenantProvisionClientID:      dependencies.Config.RuntimeTenantProvisionClientID,
		TenantProvisionSigningSecret: dependencies.Config.RuntimeTenantProvisionSigningSecret,
		ProductBrandName:             dependencies.Config.EffectiveProductBrandName(),
		CORSAllowedOrigins:           dependencies.Config.CORSAllowedOrigins, AllowDevAuthHeaders: dependencies.Config.RuntimeAllowDevIdentityHeaders,
		HealthCheckTimeout: dependencies.Config.HealthCheckTimeout,
		MaxJSONBodyBytes:   int64(dependencies.Config.HTTPMaxJSONBodyBytes),
		RequestTimeout:     dependencies.Config.CapacityRequestTimeout,
		ListenerGroupPolicies: map[runtimehttp.ListenerRouteGroup]runtimehttp.ListenerRouteGroupPolicy{
			runtimehttp.ListenerRouteGroupPublic: {
				MaxJSONBodyBytes: int64(dependencies.Config.HTTPPublicMaxJSONBodyBytes), RequestTimeout: dependencies.Config.HTTPPublicRequestTimeout,
				RateLimitPerMinute: dependencies.Config.HTTPPublicRateLimitPerMinute, IPRateLimitPerMinute: dependencies.Config.HTTPPublicRateLimitPerMinute, AuditClass: "public_listener",
				AllowedOrigins: append([]string(nil), dependencies.Config.HTTPPublicOrigins...),
			},
			runtimehttp.ListenerRouteGroupManagement: {
				MaxJSONBodyBytes: int64(dependencies.Config.HTTPManagementMaxJSONBodyBytes), RequestTimeout: dependencies.Config.HTTPManagementRequestTimeout,
				RateLimitPerMinute: dependencies.Config.HTTPManagementRateLimitPerMinute, IPRateLimitPerMinute: dependencies.Config.HTTPManagementRateLimitPerMinute, AuditClass: "tenant_governance",
				AllowedOrigins: append([]string(nil), dependencies.Config.HTTPManagementOrigins...),
			},
			runtimehttp.ListenerRouteGroupOps: {
				MaxJSONBodyBytes: int64(dependencies.Config.HTTPOpsMaxJSONBodyBytes), RequestTimeout: dependencies.Config.HTTPOpsRequestTimeout,
				RateLimitPerMinute: dependencies.Config.HTTPOpsRateLimitPerMinute, IPRateLimitPerMinute: dependencies.Config.HTTPOpsRateLimitPerMinute, AuditClass: "privileged_operations",
				AllowedOrigins: append([]string(nil), dependencies.Config.HTTPOpsOrigins...),
			},
		},
		CapacityLimits:           capacityplatform.Limits{GlobalInFlight: dependencies.Config.CapacityGlobalInFlight, TenantInFlight: dependencies.Config.CapacityTenantInFlight, UseCaseInFlight: dependencies.Config.CapacityUseCaseInFlight, RetryInFlight: dependencies.Config.CapacityRetryInFlight, GlobalRate: dependencies.Config.CapacityGlobalRatePerMinute, TenantRate: dependencies.Config.CapacityTenantRatePerMinute, UseCaseRate: dependencies.Config.CapacityUseCaseRatePerMinute, RateWindow: time.Minute, MaxTenantStates: dependencies.Config.CapacityMaxTenantStates, MaxUseCaseStates: dependencies.Config.CapacityMaxUseCaseStates, TenantStateTTL: dependencies.Config.CapacityTenantStateTTL, DegradedRatio: dependencies.Config.CapacityDegradedRatio, RecoveryRatio: dependencies.Config.CapacityRecoveryRatio, RetryAfter: dependencies.Config.CapacityRetryAfter},
		BusinessEventReplayLimit: dependencies.Config.BusinessEventReplayLimit, BusinessEventSubscriberBuffer: dependencies.Config.BusinessEventSubscriberBuffer,
		BusinessEventGlobalConnections: dependencies.Config.BusinessEventGlobalConnections, BusinessEventTenantConnections: dependencies.Config.BusinessEventTenantConnections,
		BusinessEventPrincipalConnections: dependencies.Config.BusinessEventPrincipalConnections, BusinessEventHeartbeatInterval: dependencies.Config.BusinessEventHeartbeatInterval,
		BusinessEventRetryInterval: dependencies.Config.BusinessEventRetryInterval,
		TrustedProxyCIDRs:          dependencies.Config.HTTPTrustedProxyCIDRs,
	}, runtimehttp.HTTPRouterDependencies{
		IdentityAuthentication: identityAuthentication, IdentityPrincipal: principalmodel.NewPrincipalFromIdentity, IntegrationAuthentication: integrationAuthentication,
		AuthorizationActions:  dependencies.AuthorizationActions,
		RateLimiter:           dependencies.RateLimiter,
		IdentityAuthorization: identityPrincipals,
		BusinessPrincipal: principalapplication.NewBusinessPrincipalApplicationService(principalapplication.BusinessPrincipalDependencies{
			Records: recordApplication.Repository(),
			Objects: func() []definitionmodel.ObjectSchema {
				return records.Schema().Objects
			},
			Extensions: func() []profilebindingmodel.Binding {
				return records.Schema().IdentityProfileExtensions
			},
		}),
		TenantAdmission:   tenantAdmission,
		SecurityAdmission: ipBlocklist,
		SecurityAudit:     records.Applications().Audit,
		RuntimeHealth:     records.Applications().RuntimeStatus,
		RuntimeReadiness:  records.Applications().RuntimeStatus,
		TechnicalMetrics: func(ctx context.Context) string {
			return runtimeTechnicalOpenMetrics(ctx, dependencies.Store, records.Applications().RuntimeStatus) +
				runtimeOptionalWorkerMetrics(dependencies.WorkerControl) +
				runtimeOwnerOpenMetrics(ctx, dependencies.Config.RuntimeInstanceID, dependencies.MonitoringHost)
		},
		RuntimeInstanceID:       dependencies.RuntimeInstanceID,
		OperationsControlState:  runtimeOperationsControlState(dependencies.Store),
		RuntimeReleaseAdmission: dependencies.ReleaseAdmission,
		RuntimeReleaseIntegrity: dependencies.ReleaseIntegrity,
		BusinessEventBackplane:  backplane,
		ModuleHTTPAdapters:      dependencies.ModuleHTTPAdapters,
	})
	if dependencies.ProjectHTTP != nil {
		var accountReads integrationsdk.ConnectionAccountReads
		var accountWrites integrationsdk.ConnectionAccountWrites
		if binding, ok := dependencies.IntegrationBinding.(integrationsdk.ConnectionAccountReadsBinding); ok {
			accountReads = binding.ConnectionAccountReads()
		}
		if binding, ok := dependencies.IntegrationBinding.(integrationsdk.ConnectionAccountWritesBinding); ok {
			accountWrites = binding.ConnectionAccountWrites()
		}
		engine := newProjectEngine(
			recordApplication,
			records.Applications().ReadQueries,
			records.Applications().Actions,
			records.Applications().Workflows,
			projectActionAssuranceApplication(dependencies, records.Applications().Actions),
			accountReads,
			accountWrites,
			identityProjection,
			dependencies.KnowledgeSearch,
			dependencies.RuntimeInstanceID,
			server.PrincipalFromContext,
		)
		projectHandler := dependencies.ProjectHTTP(engine)
		if projectHandler == nil {
			panic("project HTTP factory returned a nil handler")
		}
		server = runtimehttp.UseProjectHTTP(server, projectHandler)
	}
	assembly := &httpServerAssembly{
		dependencies: dependencies, server: server, callbacks: server.HandlerCallbacks(),
		recordQueries: recordApplication, publications: publications,
		metadata: records.Applications().ApplicationSchema, identityHTTP: identityAuthentication,
		principals: identityPrincipals,
	}
	assembly.wireOperationsApplication()
	assembly.bindAgentApplicationHost()
	assembly.wireRecordAndProcessHandlers()
	assembly.wireMetadataAndProjectExtensions()
	assembly.wireRuntimePublicationHandoff()
	assembly.wireTenantProvisioning(ctx)
	assembly.wireNotificationHandlers()
	server = runtimehttp.UseHandlers(server, assembly.handlers)
	server = runtimehttp.UseServiceIdentity(server, dependencies.Config.RuntimeVersion)
	server = runtimehttp.UseRuntimeReleaseIdentity(server, dependencies.ReleaseIdentity)
	return runtimehttp.UseProjectModelIdentity(server, dependencies.ProjectModel.ProjectKey, dependencies.ProjectModel.ContentHash)
}

// tenantAdmissionForIdentityBinding keeps tenant lifecycle ownership at
// the same boundary that authenticated the request. A global SaaS Identity
// binding resolves the tenant dynamically from the verified request and is
// authoritative for that tenant. Consulting this product's local
// _tenants table as a second admission source would reject every valid
// external tenant that was not provisioned into the product database.
//
// Embedded and tenant-pinned bindings still use the local administration
// store because Runtime owns their tenant lifecycle.
func tenantAdmissionForIdentityBinding(binding identitysdk.Binding, local runtimehttp.TenantAdmission) runtimehttp.TenantAdmission {
	if global, ok := binding.(identitysdk.GlobalApplicationBinding); ok && global.IsGlobalApplication() {
		return nil
	}
	return local
}

func (a *httpServerAssembly) wireTenantProvisioning(ctx context.Context) {
	if a.dependencies.Store == nil {
		return
	}
	repository := tenantprovisionpersistence.NewTenantProvisionStoreWithFailureInjector(
		a.dependencies.Store,
		a.dependencies.IdentityBinding,
		a.dependencies.ProjectModel,
		a.tenantBootstrapParticipant(),
		tenantprovisionpersistence.NewAcceptanceFailureInjector(a.dependencies.Config.TenantProvisionFailurePoint),
		a.dependencies.TenantRolePolicy,
	)
	repository.ConfigureRemoteInitialCredentialRotation(a.dependencies.Config.AuthInitialCredentialRotationRequired)
	integration := a.dependencies.IntegrationBinding
	if integration != nil && integration.Descriptor().Mode == integrationsdk.DeploymentModeModule {
		mappings := a.dependencies.ProjectExtensions.ProjectDefinitions().IntegrationMappings
		if len(mappings) > 0 {
			owner := integration.Requirements()
			repository.ConfigureIntegrationEventMappingPublication(func(ctx context.Context, tenantID string) error {
				return composition.SynchronizeTenantIntegrationEventMappings(ctx, owner, mappings, tenantID)
			})
		}
	}
	service := tenantprovisionapplication.NewTenantProvisionApplicationService(repository)
	installationIdentity, err := a.dependencies.Store.InstallationIdentity(ctx)
	if err != nil {
		panic("assemble Tenant administration cursor: " + err.Error())
	}
	cursorKey := a.dependencies.Config.AuditExportTokenKey
	if cursorKey == "" {
		cursorKey = config.DevAuditExportTokenKey
	}
	cursor, err := tenantprovisionapplication.NewTenantAdministrationCursorCodec([]byte(cursorKey), installationIdentity, nil)
	if err != nil {
		panic("assemble Tenant administration cursor: " + err.Error())
	}
	administration := tenantprovisionapplication.NewTenantAdministrationApplicationService(
		tenantprovisionpersistence.NewTenantAdministrationStore(a.dependencies.Store), cursor,
	)
	a.handlers.TenantProvision = tenantprovisionhttp.NewTenantProvisionHandler(tenantprovisionhttp.TenantProvisionDependencies{
		UseCases: service, Administration: administration, Principal: a.callbacks.Principal, DecodeJSON: a.callbacks.DecodeJSON,
		WriteJSON: a.callbacks.WriteJSON, WriteServiceError: a.callbacks.WriteServiceError,
		SecurityAudit: a.callbacks.SecurityAudit,
	})
}

func (a *httpServerAssembly) tenantBootstrapParticipant() runtimeext.TenantBootstrapParticipant {
	if a == nil || a.dependencies.ProjectExtensions == nil {
		return nil
	}
	return a.dependencies.ProjectExtensions.TenantBootstrapParticipant()
}

// wireRuntimePublicationHandoff exposes only the Runtime-owned publication
// handoff read. Product HTTP is exposed by the Integration deployment.
func (a *httpServerAssembly) wireRuntimePublicationHandoff() {
	if a.dependencies.Store == nil || a.dependencies.IntegrationBinding == nil {
		return
	}
	a.handlers.PublicationHandoff = publicationhandoffhttp.NewHandler(publicationhandoffhttp.Dependencies{
		Intents:   a.publications,
		Principal: a.callbacks.Principal, WriteJSON: a.callbacks.WriteJSON,
		WriteServiceError: a.callbacks.WriteServiceError,
		Authenticated:     a.identityHTTP.AuthenticatedFunc,
	})
}

func runtimeOptionalWorkerMetrics(workers *workerplatform.Controller) string {
	if workers == nil {
		return ""
	}
	return workers.OpenMetrics()
}

func runtimeOperationsControlState(store *persistence.RuntimeStore) func(context.Context, string, string) (bool, bool, error) {
	return func(ctx context.Context, kind, owner string) (bool, bool, error) {
		if store == nil {
			return false, false, nil
		}
		control, found, err := operationspersistence.NewOperationsStore(store).GetOperationsControl(ctx, operationsmodel.OperationsSystemPurposeRuntimeControl, operationsmodel.OperationsControlKind(kind), owner)
		return control.Active(), found, err
	}
}
