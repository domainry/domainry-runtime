package runtimehost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	"github.com/domainry/domainry-connector-sdk"
	dataexchangesdk "github.com/domainry/domainry-data-exchange-sdk"
	"github.com/domainry/domainry-foundation/logging"
	"github.com/domainry/domainry-foundation/modulehttp"
	"github.com/domainry/domainry-foundation/processhost"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityprincipal "github.com/domainry/domainry-identity-sdk/authorization/principal"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	knowledgecontract "github.com/domainry/domainry-knowledge-sdk/contract"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	notificationsdk "github.com/domainry/domainry-notification-sdk"
	reportsdk "github.com/domainry/domainry-report-sdk"
	reportmodulehost "github.com/domainry/domainry-report-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/coderuntime"
	"github.com/domainry/domainry-runtime/pkg/codingruntime"
	"github.com/domainry/domainry-runtime/pkg/databasecredential"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap"
	runtimebootstrap "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
	recordtimerprojection "github.com/domainry/domainry-runtime/runtime/domain/recordtimer/projection"
	principalcache "github.com/domainry/domainry-runtime/runtime/infrastructure/principalcache"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/redisdiagnostics"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	"github.com/domainry/domainry-runtime/runtime/platform/localization"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
	schedulersdk "github.com/domainry/domainry-scheduler-sdk"
)

// Run validates project-owned composition, freezes its Handler registry
// and owns the complete Runtime process lifecycle until shutdown.
func Run(options Options) (runErr error) {
	serviceName, err := runtimeServiceName()
	if err != nil {
		return err
	}
	observability, err := processhost.Open(context.Background(), processhost.Config{ServiceName: serviceName, ServiceVersion: options.Identity.RuntimeVersion})
	if err != nil {
		return fmt.Errorf("initialize Runtime observability: %w", err)
	}
	defer func() { runErr = observability.Finish(context.Background(), nil, runErr) }()
	dependencies := defaultServerRunDependencies()
	dependencies.processStarted = observability.Started
	dependencies.processStopping = observability.Stopping
	return runWithDependencies(options, dependencies)
}

func runtimeServiceName() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve Runtime executable identity: %w", err)
	}
	return normalizeRuntimeServiceName(executable, os.Getenv("DOMAINRY_SERVICE_NAME"))
}

func normalizeRuntimeServiceName(executable, configured string) (string, error) {
	if configured = strings.TrimSpace(configured); configured != "" {
		return configured, nil
	}
	name := strings.TrimSpace(strings.TrimSuffix(filepath.Base(executable), filepath.Ext(executable)))
	if name == "" || name == "." {
		return "", errors.New("Runtime service name is required")
	}
	return name, nil
}

type runtimeProcess interface {
	StartWorkers(context.Context)
	Routes() http.Handler
	connectorGateway() runtimeConnectorGateway
	CloseContext(context.Context) error
}

type runtimeListenerProcess interface {
	RoutesForListenerGroup(runtimehttp.ListenerRouteGroup) http.Handler
}

type runtimeModuleAdapterProcess interface {
	ModuleHTTPAdapters() []modulehttp.Adapter
}

type runtimeModuleRouteGuardProcess interface {
	GuardAuthenticatedModuleHTTPRoute(runtimehttp.ListenerRouteGroup, modulehttp.Route, http.Handler) (http.Handler, error)
}

type runtimeHTTPObservabilityProcess interface {
	HostObservabilityMiddleware(runtimehttp.ListenerRouteGroup, http.Handler) http.Handler
}

type bootstrapRuntimeProcess struct{ *bootstrap.Runtime }

func (r bootstrapRuntimeProcess) StartWorkers(ctx context.Context) {
	bootstrap.StartWorkers(ctx, r.Runtime)
}

func (r bootstrapRuntimeProcess) RoutesForListenerGroup(group runtimehttp.ListenerRouteGroup) http.Handler {
	return bootstrap.RoutesForListenerGroup(r.Runtime, group)
}

func (r bootstrapRuntimeProcess) ModuleHTTPAdapters() []modulehttp.Adapter {
	return r.Runtime.ModuleHTTPAdapters()
}

func (r bootstrapRuntimeProcess) GuardAuthenticatedModuleHTTPRoute(group runtimehttp.ListenerRouteGroup, route modulehttp.Route, next http.Handler) (http.Handler, error) {
	return r.Runtime.GuardAuthenticatedModuleHTTPRoute(group, route, next)
}

func (r bootstrapRuntimeProcess) HostObservabilityMiddleware(group runtimehttp.ListenerRouteGroup, next http.Handler) http.Handler {
	return r.Runtime.HostObservabilityMiddleware(group, next)
}

func (r bootstrapRuntimeProcess) connectorGateway() runtimeConnectorGateway {
	if r.Runtime == nil {
		return unavailableRuntimeConnectorGateway{}
	}
	return integrationRuntimeConnectorGateway{
		operations: r.Runtime.IntegrationOwnerOperations(), accountReads: r.Runtime.IntegrationOwnerAccountReads(),
		accountWrites: r.Runtime.IntegrationOwnerAccountWrites(),
		runtimeID:     r.Runtime.RuntimeInstanceID(), knowledgeDocuments: r.Runtime.KnowledgeService(), knowledgeLibraries: r.Runtime.KnowledgeService(),
	}
}

type serverRunDependencies struct {
	developmentHTTP      func(http.Handler) error
	loadConfig           func() (config.Config, config.Snapshot, error)
	loadProjectConfig    func(string) (config.Config, config.Snapshot, error)
	loadProjectResources func(string) (localization.ProjectCatalog, error)
	notifyContext        func(context.Context, ...os.Signal) (context.Context, context.CancelFunc)
	processStarted       func(context.Context, map[string]any)
	processStopping      func(context.Context, map[string]any)
	executable           func() (string, error)
	stat                 func(string) (os.FileInfo, error)
	readFile             func(string) ([]byte, error)
	prepareDatabase      func(context.Context, config.Config, bootstrap.RuntimeSchemaCapabilities, databasecredential.PasswordProvider) (*bootstrap.ProjectDatabase, error)
	newRuntime           func(context.Context, config.Config, *runtimeext.ProjectExtensionRegistry, *connector.Registry, runtimehttp.RuntimeReleaseIdentity, bootstrap.RuntimeReleaseArtifactEvidence, identitysdk.Binding, bootstrap.FoundationModuleFactories, notificationsdk.Factory, monitoringsdk.Factory, schedulersdk.Factory, dataexchangesdk.Factory, agentsdk.Factory, integrationsdk.Factory, reportsdk.Factory, *bootstrap.ProjectDatabase, bootstrap.ProjectStartupOptions) runtimeProcess
	listen               func(string, string) (net.Listener, error)
	serve                func(*http.Server, net.Listener) error
	shutdown             func(context.Context, *http.Server) error
}

func defaultServerRunDependencies() serverRunDependencies {
	return serverRunDependencies{
		loadConfig:           config.Load,
		loadProjectConfig:    config.LoadWithProjectFile,
		loadProjectResources: localization.LoadProjectCatalog,
		notifyContext:        signal.NotifyContext,
		processStarted:       logging.ProcessStarted,
		processStopping:      logging.ProcessStopping,
		executable:           os.Executable,
		stat:                 os.Stat,
		readFile:             os.ReadFile,
		prepareDatabase:      bootstrap.PrepareProjectDatabaseWithPasswordProvider,
		newRuntime: func(ctx context.Context, cfg config.Config, handlers *runtimeext.ProjectExtensionRegistry, connectors *connector.Registry, identity runtimehttp.RuntimeReleaseIdentity, evidence bootstrap.RuntimeReleaseArtifactEvidence, binding identitysdk.Binding, foundationModules bootstrap.FoundationModuleFactories, notificationFactory notificationsdk.Factory, monitoringFactory monitoringsdk.Factory, schedulerFactory schedulersdk.Factory, dataExchangeFactory dataexchangesdk.Factory, agentFactory agentsdk.Factory, integrationFactory integrationsdk.Factory, reportFactory reportsdk.Factory, database *bootstrap.ProjectDatabase, startupOptions bootstrap.ProjectStartupOptions) runtimeProcess {
			return bootstrapRuntimeProcess{Runtime: bootstrap.NewVerifiedProjectWithAllTopologyFactoriesAndDatabaseOptions(ctx, cfg, handlers, connectors, identity, evidence, binding, foundationModules, notificationFactory, monitoringFactory, schedulerFactory, dataExchangeFactory, integrationFactory, reportFactory, database, startupOptions, agentFactory)}
		},
		listen:   net.Listen,
		serve:    func(server *http.Server, listener net.Listener) error { return server.Serve(listener) },
		shutdown: func(ctx context.Context, server *http.Server) error { return server.Shutdown(ctx) },
	}
}

type runtimeActivator struct {
	handler          *bootstrap.EntrypointMux
	handlers         map[runtimehttp.ListenerRouteGroup]*bootstrap.EntrypointMux
	connectorGateway *bindableConnectorGateway
	start            func() (runtimeProcess, error)
	close            func(runtimeProcess) error
	mu               sync.Mutex
	runtime          runtimeProcess
}

func (a *runtimeActivator) entrypointHandlers() map[runtimehttp.ListenerRouteGroup]*bootstrap.EntrypointMux {
	if len(a.handlers) != 0 {
		return a.handlers
	}
	if a.handler != nil {
		return map[runtimehttp.ListenerRouteGroup]*bootstrap.EntrypointMux{
			runtimehttp.ListenerRouteGroupAll: a.handler,
		}
	}
	return nil
}

func (a *runtimeActivator) hostObservabilityMiddleware(group runtimehttp.ListenerRouteGroup, next http.Handler) http.Handler {
	a.mu.Lock()
	runtime := a.runtime
	a.mu.Unlock()
	if observer, ok := runtime.(runtimeHTTPObservabilityProcess); ok {
		return observer.HostObservabilityMiddleware(group, next)
	}
	return next
}

func (a *runtimeActivator) Activate() (err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.runtime != nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			// Bootstrap reports startup failures by panicking with the error;
			// wrapping keeps typed outcomes such as the plan-mode sentinel visible.
			if recoveredErr, ok := recovered.(error); ok {
				err = fmt.Errorf("Runtime bootstrap failed during project activation: %w", recoveredErr)
				return
			}
			err = fmt.Errorf("Runtime bootstrap failed during project activation: %v", recovered)
		}
	}()
	runtime, startErr := a.start()
	if startErr != nil {
		return startErr
	}
	a.runtime = runtime
	if listenerRuntime, ok := runtime.(runtimeListenerProcess); ok {
		for group, handler := range a.entrypointHandlers() {
			handler.SetBusiness(listenerRuntime.RoutesForListenerGroup(group))
		}
	} else {
		for _, handler := range a.entrypointHandlers() {
			handler.SetBusiness(runtime.Routes())
		}
	}
	return nil
}

func (a *runtimeActivator) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.connectorGateway != nil {
		a.connectorGateway.unbind()
	}
	if a.runtime == nil {
		return nil
	}
	process := a.runtime
	a.runtime = nil
	return a.closeRuntime(process)
}

type runtimeHTTPListener struct {
	name  string
	addr  string
	group runtimehttp.ListenerRouteGroup
}

func runtimeHTTPListeners(cfg config.Config) []runtimeHTTPListener {
	listeners := []runtimeHTTPListener{}
	if strings.TrimSpace(cfg.HTTPPublicAddr) != "" {
		listeners = append(listeners, runtimeHTTPListener{name: "public", addr: strings.TrimSpace(cfg.HTTPPublicAddr), group: runtimehttp.ListenerRouteGroupPublic})
	}
	if strings.TrimSpace(cfg.HTTPManagementAddr) != "" {
		listeners = append(listeners, runtimeHTTPListener{name: "management", addr: strings.TrimSpace(cfg.HTTPManagementAddr), group: runtimehttp.ListenerRouteGroupManagement})
	}
	if strings.TrimSpace(cfg.HTTPOpsAddr) != "" {
		listeners = append(listeners, runtimeHTTPListener{name: "ops", addr: strings.TrimSpace(cfg.HTTPOpsAddr), group: runtimehttp.ListenerRouteGroupOps})
	}
	if len(listeners) == 0 {
		listeners = append(listeners, runtimeHTTPListener{name: "legacy-all", addr: cfg.HTTPAddr(), group: runtimehttp.ListenerRouteGroupAll})
	}
	return listeners
}

func (a *runtimeActivator) closeRuntime(runtime runtimeProcess) error {
	if a.close != nil {
		return a.close(runtime)
	}
	return fmt.Errorf("Runtime activator close requires its lifecycle callback")
}

func prepareProjectExtensions(options Options) (*runtimeext.ProjectExtensionRegistry, *bindableConnectorGateway, error) {
	if err := options.Identity.Validate(); err != nil {
		return nil, nil, err
	}
	gateway := &bindableConnectorGateway{}
	extensions := runtimeext.ProjectExtensions{}
	if options.ProjectExtensions != nil {
		var err error
		extensions, err = options.ProjectExtensions(gateway)
		if err != nil {
			return nil, nil, fmt.Errorf("build project extensions: %w", err)
		}
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(extensions); err != nil {
		return nil, nil, fmt.Errorf("register project extensions: %w", err)
	}
	registry.Freeze()
	return registry, gateway, nil
}

func prepareConnectorProviders(options Options) (*connector.Registry, error) {
	registry := connector.NewRegistry()
	projects := connector.ProviderSet{}
	if options.Connectors != nil {
		var err error
		projects, err = options.Connectors(newConnectorTransportWithProcessPolicy(options.ConnectorProcesses))
		if err != nil {
			return nil, fmt.Errorf("build project Connector Providers: %w", err)
		}
	}
	if err := registry.RegisterProviderSet(projects); err != nil {
		return nil, fmt.Errorf("register project Connector Providers: %w", err)
	}
	registry.Freeze()
	return registry, nil
}

func runWithDependencies(options Options, dependencies serverRunDependencies) (runErr error) {
	checkedProject, err := prepareCheckedProject(options, dependencies.readFile)
	if err != nil {
		return fmt.Errorf("check project model and code definitions: %w", err)
	}
	projectExtensions := checkedProject.extensions
	runtimeModel := checkedProject.runtimeModel
	connectorGateway := checkedProject.connectorGateway
	connectorProviders, err := prepareConnectorProviders(options)
	if err != nil {
		return fmt.Errorf("validate project Runtime composition: %w", err)
	}
	releaseIdentity, err := runtimeReleaseIdentity(options.Identity, projectExtensions, connectorProviders)
	if err != nil {
		return fmt.Errorf("validate project Runtime release identity: %w", err)
	}
	artifactEvidence := bootstrap.RuntimeReleaseArtifactEvidence{Verified: true}
	executablePath := ""
	if dependencies.executable != nil {
		if resolvedExecutablePath, executableErr := dependencies.executable(); executableErr == nil {
			executablePath = resolvedExecutablePath
		}
	}
	frontendAssets, err := loadProjectFrontendAssets(executablePath, "", dependencies.readFile)
	if err != nil {
		return fmt.Errorf("load packaged project frontend: %w", err)
	}
	var projectCatalog localization.ProjectCatalog
	if options.ProjectI18nDir != "" {
		if dependencies.loadProjectResources == nil {
			return fmt.Errorf("configure project i18n extension: dependency is unavailable")
		}
		projectCatalog, err = dependencies.loadProjectResources(options.ProjectI18nDir)
		if err != nil {
			return fmt.Errorf("configure project i18n extension: %w", err)
		}
	}
	var cfg config.Config
	var configSnapshot config.Snapshot
	if options.ProjectConfigFile != "" {
		if dependencies.loadProjectConfig == nil {
			return fmt.Errorf("load Runtime project configuration: dependency is unavailable")
		}
		cfg, configSnapshot, err = dependencies.loadProjectConfig(options.ProjectConfigFile)
	} else {
		cfg, configSnapshot, err = dependencies.loadConfig()
	}
	if err != nil {
		return fmt.Errorf("load Runtime configuration: %w", err)
	}
	// Resolve Runtime-owned identities before any project-selected sibling
	// module factory is called. NewRuntime normalizes the same config again, but
	// Knowledge and other independently composed modules are opened first.
	cfg = runtimebootstrap.NormalizeConfig(cfg)
	if dependencies.developmentHTTP != nil {
		if err := validateDevelopmentHTTP(cfg); err != nil {
			return err
		}
	}
	// Runtime-owned record timer storage is code-owned infrastructure. It is
	// always materialized with the project model, but never authored in
	// model.json and never participates in the project content hash.
	runtimeModel.Objects = append(runtimeModel.Objects, recordtimerprojection.RecordTimerSystemObjects()...)
	runtimeSchemaCapabilities := bootstrap.ProjectSchemaCapabilities(runtimeModel, projectExtensions)
	runtimeSchemaCapabilities.ReleaseCoordination = releaseIdentity.Coordinated()
	cfg.RuntimeVersion = options.Identity.RuntimeVersion
	identityFactory := options.IdentityFactory
	if identityFactory == nil {
		return fmt.Errorf("configure Identity factory: project composition did not supply an SDK Factory")
	}
	foundationModules := bootstrap.FoundationModuleFactories{
		Audit: options.AuditFactory, Metadata: options.MetadataFactory, Lifecycle: options.LifecycleFactory,
	}
	if err := foundationModules.Validate(); err != nil {
		return fmt.Errorf("configure foundation modules: %w", err)
	}
	notificationFactory := options.NotificationFactory
	monitoringFactory := options.MonitoringFactory
	schedulerFactory := options.SchedulerFactory
	dataExchangeFactory := options.DataExchangeFactory
	agentFactory := options.AgentFactory
	integrationFactory := options.IntegrationFactory
	reportFactory := options.ReportFactory
	for _, entry := range configSnapshot.StartupReport() {
		logging.FromContext(context.Background()).Info("runtime_configuration", logging.Fields(map[string]any{
			"name": entry.Name, "source": entry.Source, "version": entry.Version, "redacted": entry.Redacted,
		})...)
	}
	logging.FromContext(context.Background()).Info("runtime_configuration_snapshot", logging.Fields(map[string]any{
		"revision": configSnapshot.Revision, "warning_count": len(configSnapshot.Warnings),
	})...)
	lifecycleCtx, stop := dependencies.notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	modulePrincipalCache, err := principalcache.Open(context.WithoutCancel(lifecycleCtx), cfg)
	if err != nil {
		return fmt.Errorf("open Identity principal cache: %w", err)
	}
	defer func() {
		if closer, ok := modulePrincipalCache.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil {
				logging.FromContext(context.WithoutCancel(lifecycleCtx)).Warn("dependency_call_failed", logging.ErrorFields(err, logging.Failure{Stage: "principal_cache_close", Dependency: "identity_principal_cache"})...)
				runErr = errors.Join(runErr, fmt.Errorf("close Identity principal cache: %w", err))
			}
		}
	}()
	principalResolverOptions := identityprincipal.Options{
		MaxCacheTTL: cfg.EffectivePrincipalCacheTTL(),
		Cache:       modulePrincipalCache,
		OnCacheError: func(err error) {
			redisdiagnostics.ObserveFallback(redisdiagnostics.ComponentPrincipalCache)
			logging.FromContext(lifecycleCtx).Warn("dependency_call_failed", logging.ErrorFields(err, logging.Failure{Stage: "principal_cache_operation", Dependency: "identity_principal_cache", Retryable: true})...)
		},
	}
	projectDatabaseConfig := cfg
	projectDatabaseConfig.DatabaseMigrationDSN = ""
	projectDatabase, err := dependencies.prepareDatabase(context.WithoutCancel(lifecycleCtx), projectDatabaseConfig, runtimeSchemaCapabilities, options.DatabasePasswordProvider)
	if err != nil {
		return fmt.Errorf("prepare project database: %w", err)
	}
	defer func() {
		if err := projectDatabase.CloseContext(context.WithoutCancel(lifecycleCtx)); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close project database: %w", err))
		}
	}()
	businessProfileProjection := newRuntimeBusinessProfileProjection(projectDatabase)
	tenantManager, err := newProjectTenantManager(context.WithoutCancel(lifecycleCtx), cfg, identityFactory, projectDatabase, projectIdentityDatabaseHandle(projectDatabase, cfg.DBPath, businessProfileProjection, projectIdentityUsageOptions{
		ApplicationKey: cfg.IdentityAudience, CursorSecret: cfg.AuditExportTokenKey,
	}), options.InitialTenantCredentialDelivery, options.InstallationAdministratorCredentialDelivery)
	if err != nil {
		return err
	}
	tenantManager.developmentIdentity = options.DevelopmentIdentity
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(lifecycleCtx), cfg.HTTPShutdownTimeout)
		defer cancel()
		if err := tenantManager.Close(closeCtx); err != nil {
			logging.FromContext(closeCtx).Error("dependency_call_failed", logging.ErrorFields(err, logging.Failure{Stage: "identity_close", Dependency: "identity"})...)
			runErr = errors.Join(runErr, fmt.Errorf("close Identity: %w", err))
		}
	}()

	listenerDefinitions := runtimeHTTPListeners(cfg)
	handlers := make(map[runtimehttp.ListenerRouteGroup]*bootstrap.EntrypointMux, len(listenerDefinitions))
	for _, listener := range listenerDefinitions {
		handlers[listener.group] = &bootstrap.EntrypointMux{}
	}
	identityRouters := make(map[runtimehttp.ListenerRouteGroup]*identityAdapterRouter, len(handlers))
	var initialModuleGuard moduleRouteGuard
	if binding := tenantManager.Binding(); binding != nil {
		initialModuleGuard, err = newModuleHTTPRouteGuard(binding, principalResolverOptions)
		if err != nil {
			return err
		}
	}
	for group, handler := range handlers {
		identityRouters[group] = newIdentityAdapterRouter(group, handler)
		identityRouters[group].corsOrigins = cfg.CORSAllowedOrigins
		if err := identityRouters[group].Bind(tenantManager.Adapters(), initialModuleGuard); err != nil {
			return fmt.Errorf("mount initialized Identity HTTP adapters: %w", err)
		}
	}
	closeRuntime := func(runtime runtimeProcess) error {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(lifecycleCtx), cfg.HTTPShutdownTimeout)
		defer cancel()
		return runtime.CloseContext(closeCtx)
	}
	mountedModuleCount := 0
	activator := &runtimeActivator{
		handlers: handlers, connectorGateway: connectorGateway,
		close: closeRuntime,
		start: func() (ready runtimeProcess, startErr error) {
			if err := tenantManager.Activate(context.WithoutCancel(lifecycleCtx), runtimeModel, projectExtensions.TenantBootstrapParticipant(), projectExtensions.BusinessHandlerDescriptors()...); err != nil {
				return nil, err
			}
			identityBinding := tenantManager.Binding()
			if identityBinding == nil {
				return nil, errors.New("initialized Tenant returned no Identity binding")
			}
			moduleGuard, err := newModuleHTTPRouteGuard(identityBinding, principalResolverOptions)
			if err != nil {
				return nil, err
			}
			browserAdapters := []modulehttp.Adapter{}
			if options.IdentityBrowserGatewayFactory != nil {
				if identityBinding.Descriptor().Mode != identitysdk.DeploymentModeSaaS {
					return nil, fmt.Errorf("Identity browser gateway is only valid for a SaaS binding")
				}
				adapter, gatewayErr := options.IdentityBrowserGatewayFactory(identityBinding)
				if gatewayErr != nil {
					return nil, fmt.Errorf("create Identity SaaS browser gateway: %w", gatewayErr)
				}
				if adapter == nil {
					return nil, fmt.Errorf("Identity SaaS browser gateway factory returned no adapter")
				}
				browserAdapters = append(browserAdapters, adapter)
			}
			for group, router := range identityRouters {
				if err := router.Bind(tenantManager.Adapters(), moduleGuard); err != nil {
					return nil, fmt.Errorf("mount Identity HTTP adapters on %s listener: %w", group, err)
				}
			}
			runtimeConfig := tenantManager.Config()
			knowledgeOptions := knowledgecontract.Options{Knowledge: options.Knowledge}
			if options.KnowledgeOptionsFactory != nil {
				knowledgeOptions, err = options.KnowledgeOptionsFactory(runtimeConfig.RuntimeInstanceID, runtimeConfig.IdentityTenantID)
				if err != nil {
					return nil, fmt.Errorf("open project Knowledge options: %w", err)
				}
			}
			var analysisTableSource reportmodulehost.AnalysisTableSource
			if options.AnalysisTableSourceFactory != nil {
				analysisTableSource, err = options.AnalysisTableSourceFactory(runtimeConfig.RuntimeInstanceID)
				if err != nil {
					return nil, fmt.Errorf("open project analysis table source: %w", err)
				}
			}
			var codeRuntime agentsdk.ConversationCodeRuntime
			if strings.TrimSpace(executablePath) != "" {
				codeRuntime, err = coderuntime.NewProcess(executablePath)
				if err != nil {
					return nil, fmt.Errorf("prepare Agent code Runtime: %w", err)
				}
			}
			var codingRuntime agentsdk.ConversationCodingRuntime
			if options.AgentCodingTenant != nil {
				configured := *options.AgentCodingTenant
				codingRuntime, err = codingruntime.New(configured)
				if err != nil {
					return nil, fmt.Errorf("prepare Agent coding Runtime: %w", err)
				}
			}
			developmentData := bootstrap.DevelopmentDataOptions{}
			if options.DevelopmentData != nil {
				developmentData = bootstrap.DevelopmentDataOptions{
					Enabled: true, Seed: options.DevelopmentData.Seed,
					RecordsPerObject: options.DevelopmentData.RecordsPerObject,
				}
			}
			runtime := dependencies.newRuntime(lifecycleCtx, runtimeConfig, projectExtensions, connectorProviders, releaseIdentity, artifactEvidence, identityBinding, foundationModules, notificationFactory, monitoringFactory, schedulerFactory, dataExchangeFactory, agentFactory, integrationFactory, reportFactory, projectDatabase, bootstrap.ProjectStartupOptions{
				ConversationCodeRuntime:        codeRuntime,
				ConversationCodingRuntime:      codingRuntime,
				ConversationToolsFactory:       options.ConversationToolsFactory,
				DevelopmentData:                developmentData,
				ProjectModel:                   runtimeModel,
				ProjectCatalog:                 projectCatalog,
				AnalysisTableSource:            analysisTableSource,
				KnowledgeFactory:               options.KnowledgeFactory,
				KnowledgeOptions:               knowledgeOptions,
				KnowledgeFiles:                 options.KnowledgeFiles,
				BlobStore:                      options.BlobStore,
				FileScanner:                    options.FileScanner,
				ProjectHTTP:                    options.ProjectHTTP,
				DeliveryFactory:                options.DeliveryFactory,
				MonitoringTraceDetailResolvers: options.MonitoringTraceDetailResolvers,
			})
			if runtime == nil {
				return nil, errors.New("Runtime bootstrap returned no process")
			}
			// Until startup returns a process, this scope owns cleanup, including
			// failures while validating project routes before workers start.
			bound := false
			defer func() {
				if ready != nil {
					return
				}
				if bound {
					connectorGateway.unbind()
				}
				if err := closeRuntime(runtime); err != nil {
					startErr = errors.Join(startErr, fmt.Errorf("close Runtime during startup: %w", err))
				}
			}()
			moduleAdapters := append([]modulehttp.Adapter(nil), tenantManager.Adapters()...)
			moduleAdapters = append(moduleAdapters, browserAdapters...)
			runtimeModuleAdapters := []modulehttp.Adapter{}
			if provider, ok := runtime.(runtimeModuleAdapterProcess); ok {
				runtimeModuleAdapters = provider.ModuleHTTPAdapters()
				moduleAdapters = append(moduleAdapters, runtimeModuleAdapters...)
			}
			if options.ProjectHTTPAdapters != nil {
				moduleAdapters = append(moduleAdapters, options.ProjectHTTPAdapters()...)
			}
			mountedModuleCount = len(moduleAdapters)
			for group, router := range identityRouters {
				hostGuard := moduleGuard
				if provider, ok := runtime.(runtimeModuleRouteGuardProcess); ok {
					hostGuard = runtimeModuleHTTPRouteGuard(group, moduleGuard, provider, runtimeModuleAdapters)
				}
				if err := router.Bind(moduleAdapters, hostGuard); err != nil {
					return nil, fmt.Errorf("mount module HTTP adapters on %s listener: %w", group, err)
				}
			}
			if bindErr := connectorGateway.bind(runtime.connectorGateway()); bindErr != nil {
				return nil, bindErr
			}
			bound = true
			runtime.StartWorkers(lifecycleCtx)
			businessProfileProjection.Publish(runtimeModel.Objects, runtimeModel.IdentityProfiles)
			return runtime, nil
		},
	}
	defer func() {
		if err := activator.Close(); err != nil {
			runErr = errors.Join(runErr, fmt.Errorf("close Runtime: %w", err))
		}
	}()
	if err := activator.Activate(); err != nil {
		return err
	}

	servers := make([]*http.Server, 0, len(listenerDefinitions))
	for _, listener := range listenerDefinitions {
		listenerHandler := http.Handler(identityRouters[listener.group])
		if listener.group == runtimehttp.ListenerRouteGroupPublic || listener.group == runtimehttp.ListenerRouteGroupAll {
			listenerHandler = frontendAssets.wrap(listenerHandler, options.ProjectHTTP != nil)
		}
		// Observability is deliberately the final listener wrapper so Runtime,
		// Module, ProjectHTTP and frontend fallbacks cannot bypass the process
		// request/trace/recovery boundary.
		listenerHandler = activator.hostObservabilityMiddleware(listener.group, listenerHandler)
		endpointCount := runtimehttp.ListenerRouteGroupEndpointCount(listener.group)
		logging.FromContext(lifecycleCtx).Info("runtime_listener_starting", logging.Fields(map[string]any{
			"listener": listener.name, "address": listener.addr,
			"listener_group": string(listener.group), "endpoint_count": endpointCount,
		})...)
		servers = append(servers, &http.Server{
			Addr:              listener.addr,
			Handler:           listenerHandler,
			ReadHeaderTimeout: cfg.HTTPReadHeaderTimeout,
			ReadTimeout:       cfg.HTTPReadTimeout,
			WriteTimeout:      cfg.HTTPWriteTimeout,
			IdleTimeout:       cfg.HTTPIdleTimeout,
			MaxHeaderBytes:    cfg.HTTPMaxHeaderBytes,
		})
	}
	if exercise := dependencies.developmentHTTP; exercise != nil {
		// The same middleware, routes and tenant authorization run synchronously.
		// Cancel the workers before the deferred module and database shutdown.
		defer stop()
		if err := lifecycleCtx.Err(); err != nil {
			return err
		}
		if err := exercise(servers[0].Handler); err != nil {
			return err
		}
		return lifecycleCtx.Err()
	}
	listeners, err := bindHTTPListeners(servers, dependencies.listen)
	if err != nil {
		return err
	}
	serveErr := make(chan error, len(servers))
	dependencies.processStarted(lifecycleCtx, map[string]any{
		"listener_count": len(servers), "module_count": mountedModuleCount,
		"project_key": runtimeModel.ProjectKey,
	})
	for index, server := range servers {
		go func(server *http.Server, listener net.Listener) { serveErr <- dependencies.serve(server, listener) }(server, listeners[index])
	}
	select {
	case err := <-serveErr:
		dependencies.processStopping(lifecycleCtx, map[string]any{"reason": "listener_stopped"})
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-lifecycleCtx.Done():
		dependencies.processStopping(context.WithoutCancel(lifecycleCtx), map[string]any{"reason": "signal"})
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(lifecycleCtx), cfg.HTTPShutdownTimeout)
		defer cancel()
		var shutdownErrors []error
		for _, server := range servers {
			if err := dependencies.shutdown(shutdownCtx, server); err != nil {
				shutdownErrors = append(shutdownErrors, err)
			}
		}
		if err := errors.Join(shutdownErrors...); err != nil {
			return err
		}
		return nil
	}
}

func bindHTTPListeners(servers []*http.Server, listen func(string, string) (net.Listener, error)) ([]net.Listener, error) {
	listeners := make([]net.Listener, 0, len(servers))
	for _, server := range servers {
		listener, err := listen("tcp", server.Addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return nil, fmt.Errorf("bind Runtime HTTP listener: %w", err)
		}
		listeners = append(listeners, listener)
	}
	return listeners, nil
}
