package runtimehost

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityprincipal "github.com/domainry/domainry-identity-sdk/authorization/principal"
	identityhttpapi "github.com/domainry/domainry-identity-sdk/httpapi"
	identitymodulehost "github.com/domainry/domainry-identity-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap"
	runtimebootstrap "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	appschemapersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/appschema"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type projectTenantManager struct {
	mu                        sync.Mutex
	cfg                       config.Config
	factory                   identitysdk.Factory
	database                  *bootstrap.ProjectDatabase
	handle                    identitysdk.DatabaseHandle
	bootstrap                 identitysdk.BootstrapBinding
	binding                   identitysdk.Binding
	adapters                  []identityhttpapi.Adapter
	bootstrapRoleCatalog      identitysdk.ProjectRoleCatalog
	credentialDelivery        InitialTenantCredentialDelivery
	installationAdminDelivery InstallationAdministratorCredentialDelivery
	developmentIdentity       *DevelopmentIdentityOptions
}

func newProjectTenantManager(ctx context.Context, cfg config.Config, factory identitysdk.Factory, database *bootstrap.ProjectDatabase, handle identitysdk.DatabaseHandle, delivery InitialTenantCredentialDelivery, installationAdminDelivery ...InstallationAdministratorCredentialDelivery) (*projectTenantManager, error) {
	manager := &projectTenantManager{cfg: cfg, factory: factory, database: database, handle: handle, credentialDelivery: delivery}
	if len(installationAdminDelivery) > 0 {
		manager.installationAdminDelivery = installationAdminDelivery[0]
	}
	installation, found, err := tenantprovision.LoadInstallation(ctx, database)
	if err != nil {
		return nil, err
	}
	if _, external := factory.(identitysdk.ExternalDatabaseFactory); external && !found {
		installationTenantID := strings.TrimSpace(cfg.ExternalIdentityInstallationTenantID)
		if installationTenantID == "" {
			installationTenantID = strings.TrimSpace(cfg.IdentityTenantID)
		}
		if installationTenantID == "" {
			return nil, fmt.Errorf("EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID is required when external Identity is installation-global")
		}
		installation, err = tenantprovision.InitializeExternalInstallation(ctx, database, installationTenantID)
		if err != nil {
			return nil, err
		}
		found = true
	}
	if found {
		if err := manager.bindInitializedIdentity(ctx, installation); err != nil {
			return nil, err
		}
		return manager, nil
	}
	if manager.credentialDelivery == nil && strings.TrimSpace(cfg.InitialTenantCredentialFile) != "" {
		manager.credentialDelivery, err = NewInitialTenantCredentialFileDelivery(cfg.InitialTenantCredentialFile)
		if err != nil {
			return nil, err
		}
	}
	bootstrapFactory, ok := factory.(identitysdk.BootstrapDatabaseFactory)
	if !ok {
		return nil, fmt.Errorf("initial Tenant requires an embedded Identity BootstrapDatabaseFactory")
	}
	bootstrapBinding, err := bootstrapFactory.OpenBootstrapWithDatabase(ctx, identitysdk.ApplicationKey(cfg.IdentityAudience), handle)
	if err != nil {
		return nil, fmt.Errorf("open initial Tenant Identity bootstrap: %w", err)
	}
	if bootstrapBinding == nil {
		return nil, fmt.Errorf("Identity bootstrap factory returned no binding")
	}
	if err := bindIdentityOperationsPersistence(bootstrapBinding, "Identity bootstrap"); err != nil {
		_ = bootstrapBinding.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	manager.bootstrap = bootstrapBinding
	return manager, nil
}

func (manager *projectTenantManager) Activate(ctx context.Context, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant, handlerDescriptors ...runtimeext.HandlerDescriptor) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.binding != nil && manager.binding.Descriptor().Mode == identitysdk.DeploymentModeExternal {
		for _, handler := range handlerDescriptors {
			if handler.TargetOrganization != nil || handler.OrganizationUnitDelivery != nil || handler.IdentityHandlerDelivery != nil || handler.AccountErasure != nil || handler.OrganizationUnitCatalog != nil || handler.TenantIdentityUsage != nil {
				return fmt.Errorf("external identity does not provide organization or account administration required by handler %q", handler.ActionKey)
			}
		}
		if host, ok := manager.handle.ExternalTenants.(*runtimeExternalTenantHost); ok {
			host.configure(model, participant)
		}
		return nil
	}
	// Bootstrap receives only the validated Tenant-login subset. Ordinary
	// publication later receives the complete catalog, including validated
	// internal service roles.
	roleCatalog, err := runtimebootstrap.RuntimeTenantBootstrapRoleCatalog(model.Objects, model.Roles, model.InitialTenantAdministratorRole, model.ProjectKey, handlerDescriptors...)
	if err != nil {
		return fmt.Errorf("compile roles for initial Tenant: %w", err)
	}
	initialRoleCatalog := roleCatalog
	if manager.bootstrap != nil && manager.cfg.InstallationAdministratorBootstrapEnabled {
		initialRoleCatalog, err = runtimebootstrap.RuntimeInstallationTenantBootstrapRoleCatalog(model.Objects, model.Roles, model.InitialTenantAdministratorRole, model.ProjectKey, handlerDescriptors...)
		if err != nil {
			return fmt.Errorf("compile installation roles for initial Tenant: %w", err)
		}
	}
	rolePolicy, err := tenantprovision.NewTenantBootstrapRolePolicyEvidence(initialRoleCatalog)
	if err != nil {
		return fmt.Errorf("compile role-policy evidence for initial Tenant: %w", err)
	}
	manager.bootstrapRoleCatalog = roleCatalog
	model.InitialTenantAdministratorRole = roleCatalog.InitialTenantAdministratorRoleKey
	if manager.binding != nil {
		return manager.bindTenantBootstrapCatalogs(ctx, manager.binding)
	}
	if manager.bootstrap == nil {
		return fmt.Errorf("initial Tenant bootstrap is unavailable")
	}
	if manager.credentialDelivery == nil {
		return fmt.Errorf("initial Tenant credential delivery is required before initialization")
	}
	if err := manager.bindTenantBootstrapCatalogsWithRoleCatalog(ctx, manager.bootstrap, initialRoleCatalog); err != nil {
		return err
	}
	applicationSchema := appschemapersistence.NewApplicationSchemaStore(manager.database)
	applicationSchemaScope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "prepare application object storage before initial Tenant")
	if err := applicationSchema.MaterializeProjectObjects(ctx, applicationSchemaScope, model); err != nil {
		return fmt.Errorf("materialize application object storage before initial Tenant: %w", err)
	}
	request, err := initialTenantRequest(manager.cfg)
	if err != nil {
		return err
	}
	fixtures, hasDevelopmentIdentity, err := developmentIdentityRequest(manager.cfg, manager.developmentIdentity)
	if err != nil {
		return err
	}
	initialization := tenantprovision.NewTenantInitializationStoreWithParticipant(manager.database, manager.bootstrap, model, participant, rolePolicy)
	if hasDevelopmentIdentity {
		initialization = tenantprovision.NewTenantInitializationStoreWithParticipantAndAcceptanceFixtures(manager.database, manager.bootstrap, model, participant, fixtures, rolePolicy)
	}
	if stager, ok := manager.credentialDelivery.(InitialTenantCredentialStager); ok {
		initialization.ConfigureInitialTenantCredentialStaging(func(ctx context.Context, prepared tenantprovisionmodel.Result) error {
			return stager.StageInitialTenantCredential(ctx, InitialTenantCredential{
				TenantID: prepared.TenantID, CanonicalCode: prepared.CanonicalCode, LoginID: prepared.AdminLoginID,
				InitialPassword: prepared.InitialPassword, MustChangePassword: prepared.MustChangePassword,
			})
		})
	}
	result, err := initialization.Initialize(ctx, request)
	if err != nil {
		return fmt.Errorf("initialize first Tenant atomically: %w", err)
	}
	var deliveryErr error
	if result.CredentialDelivery != tenantprovisionmodel.CredentialDelivered || strings.TrimSpace(result.InitialPassword) == "" {
		deliveryErr = &InitialTenantCredentialDeliveryError{CanonicalCode: result.CanonicalCode}
	} else {
		acknowledgment, credentialErr := manager.credentialDelivery.DeliverInitialTenantCredential(context.WithoutCancel(ctx), InitialTenantCredential{
			TenantID: result.TenantID, CanonicalCode: result.CanonicalCode, LoginID: result.AdminLoginID,
			InitialPassword: result.InitialPassword, MustChangePassword: result.MustChangePassword,
		})
		if credentialErr != nil || !acknowledgment.Accepted {
			deliveryErr = &InitialTenantCredentialDeliveryError{CanonicalCode: result.CanonicalCode, Cause: credentialErr}
		}
	}
	result.InitialPassword = ""
	if err := manager.bootstrap.Close(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("close Identity bootstrap after initial Tenant: %w", err)
	}
	manager.bootstrap = nil
	installation, found, err := tenantprovision.LoadInstallation(ctx, manager.database)
	if err != nil {
		return fmt.Errorf("verify committed initial Tenant: %w", err)
	}
	if !found || installation.TenantID != result.TenantID {
		return fmt.Errorf("verify committed initial Tenant: authority does not match transaction result")
	}
	if err := manager.bindInitializedIdentity(ctx, installation); err != nil {
		return err
	}
	return deliveryErr
}

func developmentIdentityRequest(cfg config.Config, options *DevelopmentIdentityOptions) (identitysdk.TenantAcceptanceFixtureRequest, bool, error) {
	if options == nil || len(options.Organizations) == 0 && len(options.Actors) == 0 {
		return identitysdk.TenantAcceptanceFixtureRequest{}, false, nil
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Environment)) {
	case "development":
	default:
		return identitysdk.TenantAcceptanceFixtureRequest{}, false, fmt.Errorf("development identities are forbidden in environment %q", cfg.Environment)
	}
	request := identitysdk.TenantAcceptanceFixtureRequest{
		Organizations: make([]identitysdk.TenantAcceptanceOrganization, 0, len(options.Organizations)),
		Actors:        make([]identitysdk.TenantAcceptanceActor, 0, len(options.Actors)),
	}
	for _, organization := range options.Organizations {
		request.Organizations = append(request.Organizations, identitysdk.TenantAcceptanceOrganization{
			ID: strings.TrimSpace(organization.ID), Code: strings.TrimSpace(organization.Code), Name: strings.TrimSpace(organization.Name), NodeType: strings.TrimSpace(organization.NodeType),
		})
	}
	for _, actor := range options.Actors {
		request.Actors = append(request.Actors, identitysdk.TenantAcceptanceActor{
			ID: strings.TrimSpace(actor.ID), LoginID: strings.TrimSpace(actor.LoginID), Name: strings.TrimSpace(actor.Name),
			RoleKey: strings.TrimSpace(actor.RoleKey), OrganizationID: strings.TrimSpace(actor.OrganizationID),
			ManagerUserID: strings.TrimSpace(actor.ManagerUserID), InitialPassword: actor.InitialPassword,
		})
	}
	return request, true, nil
}

func (manager *projectTenantManager) bindTenantBootstrapCatalogs(ctx context.Context, target any) error {
	return manager.bindTenantBootstrapCatalogsWithRoleCatalog(ctx, target, manager.bootstrapRoleCatalog)
}

func (manager *projectTenantManager) bindTenantBootstrapCatalogsWithRoleCatalog(ctx context.Context, target any, roleCatalog identitysdk.ProjectRoleCatalog) error {
	if _, supportsTenantBootstrap := target.(identitysdk.TenantIdentityBootstrap); !supportsTenantBootstrap {
		return nil
	}
	roleBinder, ok := target.(identitysdk.BootstrapProjectRoleCatalogBinder)
	if !ok {
		return fmt.Errorf("embedded Identity binding does not accept the trusted Tenant role catalog")
	}
	if err := roleBinder.BindBootstrapProjectRoleCatalog(ctx, roleCatalog); err != nil {
		return fmt.Errorf("bind roles for Tenant bootstrap: %w", err)
	}
	return nil
}

func initialTenantRequest(cfg config.Config) (tenantprovisionmodel.Request, error) {
	applicationBootstrap := map[string]any{}
	applicationBootstrapJSON := strings.TrimSpace(cfg.InitialTenantApplicationBootstrapJSON)
	if applicationBootstrapJSON == "" {
		applicationBootstrapJSON = "{}"
	}
	bootstrapDecoder := json.NewDecoder(bytes.NewBufferString(applicationBootstrapJSON))
	bootstrapDecoder.UseNumber()
	if err := bootstrapDecoder.Decode(&applicationBootstrap); err != nil {
		return tenantprovisionmodel.Request{}, fmt.Errorf("INITIAL_TENANT_APPLICATION_BOOTSTRAP_JSON must be one JSON object: %w", err)
	}
	if err := requireJSONEOF(bootstrapDecoder); err != nil {
		return tenantprovisionmodel.Request{}, fmt.Errorf("INITIAL_TENANT_APPLICATION_BOOTSTRAP_JSON must contain exactly one JSON object: %w", err)
	}
	initialPassword, mustChangePassword, err := initialTenantAdministratorCredential(cfg)
	if err != nil {
		return tenantprovisionmodel.Request{}, err
	}
	return tenantprovisionmodel.Request{
		RequestID: strings.TrimSpace(cfg.InitialTenantRequestID), TenantCode: strings.TrimSpace(cfg.InitialTenantCode),
		TenantName: strings.TrimSpace(cfg.InitialTenantName), AdminLoginID: strings.TrimSpace(cfg.InitialTenantAdminLoginID),
		AdminName: strings.TrimSpace(cfg.InitialTenantAdminName), InitialAdminPassword: initialPassword,
		InitialAdminMustChangePassword: mustChangePassword, ApplicationBootstrap: applicationBootstrap,
	}, nil
}

func requireJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err == nil {
		return fmt.Errorf("unexpected trailing JSON value")
	} else if err != io.EOF {
		return err
	}
	return nil
}

func (manager *projectTenantManager) bindInitializedIdentity(ctx context.Context, installation tenantprovision.Installation) error {
	cfg, err := resolveInstallationConfig(manager.cfg, installation)
	if err != nil {
		return err
	}
	binding, adapters, err := openProjectIdentity(ctx, cfg, manager.factory, manager.handle)
	if err != nil {
		return err
	}
	if err := bindEmbeddedIdentityOperations(binding); err != nil {
		_ = binding.Close(context.WithoutCancel(ctx))
		return err
	}
	// Repair legacy tenants before any browser routes become ready. Registration
	// remains owned by Identity and preserves administrator-owned application status.
	if manager.handle.TenantResolver != nil && binding.Descriptor().Mode == identitysdk.DeploymentModeModule {
		tenants, err := tenantprovision.ActiveIdentityTenants(ctx, manager.database, "")
		if err != nil {
			_ = binding.Close(context.WithoutCancel(ctx))
			return err
		}
		for _, tenantID := range tenants {
			_, err := binding.Applications().Register(ctx, identitysdk.ApplicationRegistration{
				Application: identitysdk.ApplicationRef{TenantID: identitysdk.TenantID(tenantID), ApplicationKey: identitysdk.ApplicationKey(cfg.IdentityAudience)}, RedirectURLs: cfg.IdentityRedirectURLs,
			})
			if err != nil {
				_ = binding.Close(context.WithoutCancel(ctx))
				return fmt.Errorf("reconcile tenant Identity application: %w", err)
			}
		}
	}
	if err := manager.publishInstallationAdministratorRole(ctx, binding, installation); err != nil {
		_ = binding.Close(context.WithoutCancel(ctx))
		return err
	}
	if err := manager.ensureInstallationAdministrator(ctx, binding, installation); err != nil {
		_ = binding.Close(context.WithoutCancel(ctx))
		return err
	}
	if len(manager.bootstrapRoleCatalog.Roles) != 0 {
		if err := manager.bindTenantBootstrapCatalogs(ctx, binding); err != nil {
			_ = binding.Close(context.WithoutCancel(ctx))
			return err
		}
	}
	if authority, ok := manager.handle.TenantIdentityUsageAuthority.(*runtimeTenantIdentityUsageAuthority); ok {
		authenticator, resolverErr := identityprincipal.NewAuthenticator(binding, identityprincipal.Options{})
		if resolverErr != nil {
			_ = binding.Close(context.WithoutCancel(ctx))
			return fmt.Errorf("initialize Tenant identity usage authority: %w", resolverErr)
		}
		if bindErr := authority.BindAuthenticator(authenticator); bindErr != nil {
			_ = binding.Close(context.WithoutCancel(ctx))
			return fmt.Errorf("bind Tenant identity usage authority: %w", bindErr)
		}
	}
	manager.cfg, manager.binding, manager.adapters = cfg, binding, adapters
	return nil
}

func (manager *projectTenantManager) publishInstallationAdministratorRole(ctx context.Context, binding identitysdk.Binding, installation tenantprovision.Installation) error {
	if !manager.cfg.InstallationAdministratorBootstrapEnabled {
		return nil
	}
	publisher, ok := binding.(identitysdk.ProjectRoleCatalogPublisher)
	if !ok {
		return fmt.Errorf("explicit installation administrator bootstrap requires embedded Identity role publication")
	}
	catalog, err := runtimebootstrap.RuntimeInstallationTenantProjectRoleCatalog(nil, nil, installation.TenantID, manager.bootstrapRoleCatalog.SourceOwner)
	if err != nil {
		return fmt.Errorf("compile installation administrator role: %w", err)
	}
	if _, err := publisher.PublishProjectRoles(ctx, catalog); err != nil {
		return fmt.Errorf("publish installation administrator role: %w", err)
	}
	return nil
}

func (manager *projectTenantManager) ensureInstallationAdministrator(ctx context.Context, binding identitysdk.Binding, installation tenantprovision.Installation) (err error) {
	if !manager.cfg.InstallationAdministratorBootstrapEnabled {
		return nil
	}
	provider, ok := binding.(identitysdk.EmbeddedInstallationAdministratorBootstrapBinding)
	if !ok || provider.InstallationAdministratorBootstrap() == nil {
		return fmt.Errorf("explicit installation administrator bootstrap requires an embedded Identity capability")
	}
	capability := provider.InstallationAdministratorBootstrap()
	tx, err := manager.database.DB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return fmt.Errorf("begin installation administrator bootstrap: %w", err)
	}
	var receipt identitymodulehost.InstallationAdministratorBootstrapReceipt
	committed, completionAttempted := false, false
	defer func() {
		if committed {
			return
		}
		_ = tx.Rollback()
		if receipt.ReceiptID == "" || completionAttempted {
			return
		}
		completionAttempted = true
		completionErr := capability.CompleteInstallationAdministratorBootstrapV1(context.WithoutCancel(ctx), identitymodulehost.InstallationAdministratorBootstrapCompletion{
			TenantID: receipt.TenantID, ReceiptID: receipt.ReceiptID, Outcome: identitysdk.TenantIdentityBootstrapTransactionRolledBack,
		})
		if completionErr != nil && err == nil {
			err = completionErr
		}
	}()
	receipt, err = capability.BootstrapInstallationAdministratorV1(ctx, identitymodulehost.InstallationAdministratorBootstrapRequest{
		ContractVersion: identitymodulehost.CurrentInstallationAdministratorBootstrapContractVersion,
		ContractHash:    identitymodulehost.CurrentInstallationAdministratorBootstrapContractHash,
		InvocationID:    strings.TrimSpace(manager.cfg.InstallationAdministratorRequestID), TenantID: strings.TrimSpace(installation.TenantID),
		LoginID: strings.TrimSpace(manager.cfg.InstallationAdministratorLoginID), Name: strings.TrimSpace(manager.cfg.InstallationAdministratorName),
	}, identitysdk.EmbeddedTransaction{Executor: tx})
	if err != nil {
		return fmt.Errorf("bootstrap installation administrator: %w", err)
	}
	if receipt.ContractVersion != identitymodulehost.CurrentInstallationAdministratorBootstrapContractVersion ||
		receipt.ContractHash != identitymodulehost.CurrentInstallationAdministratorBootstrapContractHash ||
		receipt.TenantID != strings.TrimSpace(installation.TenantID) || receipt.RoleKey != identitymodulehost.InstallationAdministratorRoleKey ||
		strings.TrimSpace(receipt.ReceiptID) == "" || strings.TrimSpace(receipt.UserID) == "" || strings.TrimSpace(receipt.LoginID) == "" {
		return fmt.Errorf("Identity returned an invalid installation administrator receipt")
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit installation administrator bootstrap: %w", err)
	}
	committed = true
	if receipt.Replayed {
		if receipt.CredentialDelivered {
			return nil
		}
		return &InstallationAdministratorCredentialDeliveryError{}
	}
	completionAttempted = true
	if err = capability.CompleteInstallationAdministratorBootstrapV1(context.WithoutCancel(ctx), identitymodulehost.InstallationAdministratorBootstrapCompletion{
		TenantID: receipt.TenantID, ReceiptID: receipt.ReceiptID, Outcome: identitysdk.TenantIdentityBootstrapTransactionCommitted,
	}); err != nil {
		return &InstallationAdministratorCredentialDeliveryError{Cause: err}
	}
	credential, err := capability.ClaimInstallationAdministratorCredentialV1(ctx, identitymodulehost.InstallationAdministratorCredentialClaim{TenantID: receipt.TenantID, ReceiptID: receipt.ReceiptID})
	if err != nil {
		return &InstallationAdministratorCredentialDeliveryError{Cause: err}
	}
	delivery := manager.installationAdminDelivery
	if delivery == nil {
		delivery, err = NewInstallationAdministratorCredentialFileDelivery(manager.cfg.InstallationAdministratorCredentialFile)
		if err != nil {
			return &InstallationAdministratorCredentialDeliveryError{Cause: err}
		}
	}
	canonicalCode, err := manager.installationTenantCanonicalCode(ctx, installation.TenantID)
	if err != nil {
		return &InstallationAdministratorCredentialDeliveryError{Cause: err}
	}
	acknowledgment, deliveryErr := delivery.DeliverInstallationAdministratorCredential(context.WithoutCancel(ctx), InstallationAdministratorCredential{
		CanonicalTenantCode: canonicalCode, LoginID: credential.LoginID, InitialPassword: credential.InitialPassword, MustChangePassword: credential.MustChangePassword,
	})
	credential.InitialPassword = ""
	if deliveryErr != nil || !acknowledgment.Accepted {
		return &InstallationAdministratorCredentialDeliveryError{Cause: deliveryErr}
	}
	if err := capability.AcknowledgeInstallationAdministratorCredentialDeliveryV1(context.WithoutCancel(ctx), identitymodulehost.InstallationAdministratorCredentialDeliveryAcknowledgment{
		TenantID: receipt.TenantID, ReceiptID: receipt.ReceiptID,
	}); err != nil {
		return &InstallationAdministratorCredentialDeliveryError{Cause: err}
	}
	return nil
}

func (manager *projectTenantManager) installationTenantCanonicalCode(ctx context.Context, tenantID string) (string, error) {
	statement, arguments, err := query.NewSelectBuilder(manager.database.RuntimeRenderer(), "_tenants").
		Columns("canonical_code").Where(query.Equal("id", strings.TrimSpace(tenantID))).Limit(1).Build()
	if err != nil {
		return "", err
	}
	var canonicalCode string
	if err := manager.database.DB().QueryRowContext(ctx, statement, arguments...).Scan(&canonicalCode); err != nil {
		return "", err
	}
	canonicalCode = strings.TrimSpace(canonicalCode)
	if canonicalCode == "" {
		return "", fmt.Errorf("installation Tenant canonical code is unavailable")
	}
	return canonicalCode, nil
}

func resolveInstallationConfig(cfg config.Config, installation tenantprovision.Installation) (config.Config, error) {
	expected := map[string]string{
		"EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID": installation.TenantID,
		"IDENTITY_TENANT_ID":                       installation.TenantID,
		"NOTIFICATION_TENANT_ID":                   installation.TenantID,
	}
	configured := map[string]string{
		"EXTERNAL_IDENTITY_INSTALLATION_TENANT_ID": cfg.ExternalIdentityInstallationTenantID,
		"IDENTITY_TENANT_ID":                       cfg.IdentityTenantID,
		"NOTIFICATION_TENANT_ID":                   cfg.NotificationTenantID,
	}
	for name, actual := range configured {
		if actual = strings.TrimSpace(actual); actual != "" && actual != expected[name] {
			return config.Config{}, fmt.Errorf("%s=%q conflicts with initialized Tenant %q", name, actual, expected[name])
		}
	}
	cfg.IdentityTenantID = installation.TenantID
	cfg.NotificationTenantID = installation.TenantID
	return cfg, nil
}

func (manager *projectTenantManager) Config() config.Config {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.cfg
}

func (manager *projectTenantManager) Binding() identitysdk.Binding {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.binding
}

func (manager *projectTenantManager) Adapters() []identityhttpapi.Adapter {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return append([]identityhttpapi.Adapter(nil), manager.adapters...)
}

func (manager *projectTenantManager) Close(ctx context.Context) error {
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.binding != nil {
		return manager.binding.Close(ctx)
	}
	if manager.bootstrap != nil {
		return manager.bootstrap.Close(ctx)
	}
	return nil
}
