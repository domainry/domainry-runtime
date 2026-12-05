package tenantprovision

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/entityid"
	sharedoperation "github.com/domainry/domainry-foundation/operation"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	metadatamodulehost "github.com/domainry/domainry-metadata-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-orm/recordschema"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	tenantprovisionvalidation "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/validation"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

const (
	tenantProvisioningReceiptTable = sharedoperation.TableName
	tenantProvisioningPurpose      = "tenant_provisioning"
	tenantProvisioningOwner        = "tenant"
	tenantProvisioningKind         = "tenant.provisioning"
	tenantProvisioningAction       = "runtime.tenant.provision"
)

type TenantProvisionStore struct {
	runtime                              *database.RuntimeStore
	bootstrap                            identitysdk.TenantIdentityBootstrap
	model                                projectmodel.RuntimeModel
	rolePolicy                           TenantBootstrapRolePolicyEvidence
	remoteInitialAdminMustChangePassword bool
	participant                          runtimeext.TenantBootstrapParticipant
	publishIntegrationEventMappings      func(context.Context, string) error
	stageInitialTenantCredential         func(context.Context, tenantprovisionmodel.Result) error
	acceptanceFixtureProvisioner         identitysdk.EmbeddedTenantAcceptanceFixtureProvisioner
	acceptanceFixtureRequest             identitysdk.TenantAcceptanceFixtureRequest
	acceptanceFixturesConfigured         bool
	failures                             FailureInjector
}

// TenantBootstrapRolePolicyEvidence is the host-side expectation for the
// role-policy evidence returned by Identity's bootstrap receipt. It is
// derived from the exact catalog sent to Identity through the SDK's shared
// canonicalization function.
type TenantBootstrapRolePolicyEvidence struct {
	RoleCatalogSHA256                 string
	InitialTenantAdministratorRoleKey string
}

func NewTenantBootstrapRolePolicyEvidence(catalog identitysdk.ProjectRoleCatalog) (TenantBootstrapRolePolicyEvidence, error) {
	digest, err := identitysdk.TenantBootstrapProjectRoleCatalogSHA256(catalog)
	if err != nil {
		return TenantBootstrapRolePolicyEvidence{}, err
	}
	administratorRoleKey := strings.TrimSpace(catalog.InitialTenantAdministratorRoleKey)
	if administratorRoleKey == "" {
		return TenantBootstrapRolePolicyEvidence{}, fmt.Errorf("Tenant bootstrap initial administrator role is required")
	}
	return TenantBootstrapRolePolicyEvidence{
		RoleCatalogSHA256:                 digest,
		InitialTenantAdministratorRoleKey: administratorRoleKey,
	}, nil
}

// NewTenantProvisionStore accepts an ordinary initialized Binding, but the
// provisioning path requires its single current bootstrap capability.
func NewTenantProvisionStore(store *database.RuntimeStore, binding identitysdk.Binding, model projectmodel.RuntimeModel, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	bootstrap, _ := binding.(identitysdk.TenantIdentityBootstrap)
	return &TenantProvisionStore{
		runtime: store, bootstrap: bootstrap, model: model, rolePolicy: firstTenantBootstrapRolePolicy(rolePolicy),
		remoteInitialAdminMustChangePassword: true,
	}
}

func NewTenantProvisionStoreWithParticipant(store *database.RuntimeStore, binding identitysdk.Binding, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	result := NewTenantProvisionStore(store, binding, model, rolePolicy...)
	result.participant = participant
	return result
}

func NewTenantInitializationStore(store *database.RuntimeStore, binding identitysdk.BootstrapBinding, model projectmodel.RuntimeModel, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	return &TenantProvisionStore{
		runtime: store, bootstrap: binding, model: model, rolePolicy: firstTenantBootstrapRolePolicy(rolePolicy),
		remoteInitialAdminMustChangePassword: true,
	}
}

func NewTenantInitializationStoreWithParticipant(store *database.RuntimeStore, binding identitysdk.BootstrapBinding, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	result := NewTenantInitializationStore(store, binding, model, rolePolicy...)
	result.participant = participant
	return result
}

// NewTenantInitializationStoreWithParticipantAndAcceptanceFixtures keeps
// explicitly enabled development identities inside the host-owned first
// Tenant transaction. Ordinary initialization never reaches this seam.
func NewTenantInitializationStoreWithParticipantAndAcceptanceFixtures(store *database.RuntimeStore, binding identitysdk.BootstrapBinding, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant, fixtures identitysdk.TenantAcceptanceFixtureRequest, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	result := NewTenantInitializationStoreWithParticipant(store, binding, model, participant, rolePolicy...)
	result.acceptanceFixturesConfigured = true
	result.acceptanceFixtureRequest = fixtures
	if provider, ok := binding.(identitysdk.EmbeddedTenantAcceptanceFixtureProvisionerBinding); ok {
		result.acceptanceFixtureProvisioner = provider.TenantAcceptanceFixtureProvisioner()
	}
	return result
}

func NewTenantProvisionStoreWithFailureInjector(store *database.RuntimeStore, binding identitysdk.Binding, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant, failures FailureInjector, rolePolicy ...TenantBootstrapRolePolicyEvidence) *TenantProvisionStore {
	result := NewTenantProvisionStoreWithParticipant(store, binding, model, participant, rolePolicy...)
	result.failures = failures
	return result
}

func firstTenantBootstrapRolePolicy(policies []TenantBootstrapRolePolicyEvidence) TenantBootstrapRolePolicyEvidence {
	if len(policies) == 0 {
		return TenantBootstrapRolePolicyEvidence{}
	}
	return policies[0]
}

// ConfigureRemoteInitialCredentialRotation binds remote Tenant
// provisioning to the same Runtime-owned policy used to configure embedded
// Identity. The HTTP request cannot select or override this value.
func (store *TenantProvisionStore) ConfigureRemoteInitialCredentialRotation(required bool) {
	if store != nil {
		store.remoteInitialAdminMustChangePassword = required
	}
}

// ConfigureIntegrationEventMappingPublication binds the embedded Integration
// publisher to the Runtime tenant transaction.
func (store *TenantProvisionStore) ConfigureIntegrationEventMappingPublication(publish func(context.Context, string) error) {
	store.publishIntegrationEventMappings = publish
}

// ConfigureInitialTenantCredentialStaging prepares an installation-only
// credential after all database writes and before commit.
func (store *TenantProvisionStore) ConfigureInitialTenantCredentialStaging(stage func(context.Context, tenantprovisionmodel.Result) error) {
	store.stageInitialTenantCredential = stage
}

func (store *TenantProvisionStore) Provision(ctx context.Context, request tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error) {
	// A remotely provisioned Tenant must not accept an administrator secret
	// from the HTTP request. Generate the one-time credential inside Runtime,
	// after replay detection, so a retry observes the durable receipt instead of
	// producing a different idempotency fingerprint.
	request.InitialAdminPassword = ""
	request.InitialAdminMustChangePassword = store.remoteInitialAdminMustChangePassword
	return store.provision(ctx, request, false)
}

func (store *TenantProvisionStore) Initialize(ctx context.Context, request tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error) {
	return store.provision(ctx, request, true)
}

func (store *TenantProvisionStore) provision(ctx context.Context, request tenantprovisionmodel.Request, initialize bool) (result tenantprovisionmodel.Result, err error) {
	request = tenantprovisionvalidation.NormalizeRequest(request)
	if store == nil || store.runtime == nil || store.bootstrap == nil {
		return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrIdentityUnavailable
	}
	if err := tenantprovisionvalidation.ValidateRequest(request); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if initialize && (request.InitialAdminPassword == "" || len(request.InitialAdminPassword) > 72) {
		return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrInvalid
	}
	if err := store.validateApplicationBootstrapRequest(request.ApplicationBootstrap); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	applicationInput, err := database.MarshalTimeJSON(request.ApplicationBootstrap)
	if err != nil {
		return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrInvalid
	}
	fingerprint := requestFingerprint(request, applicationInput)
	if replay, found, replayErr := store.receipt(ctx, request.RequestID, fingerprint); found || replayErr != nil {
		if replayErr != nil {
			return tenantprovisionmodel.Result{}, replayErr
		}
		replay.Replayed = true
		replay.CredentialDelivery = tenantprovisionmodel.CredentialUnavailableResetRequired
		return replay, nil
	}
	if !initialize {
		request.InitialAdminPassword, err = randomInitialAdministratorPassword()
		if err != nil {
			return tenantprovisionmodel.Result{}, err
		}
	}

	_, initialized, err := LoadInstallation(ctx, store.runtime)
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if initialize && initialized {
		return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrAlreadyInitialized
	}
	if !initialize && !initialized {
		return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrInitializationRequired
	}

	tenantID, err := randomID("ws")
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	companyID, err := randomID("company")
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	adminUserID, err := randomID("user")
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	result = tenantprovisionmodel.Result{
		TenantID: tenantID, CompanyID: companyID,
		InitialAdminUserID: adminUserID, CanonicalCode: request.TenantCode,
		AdminLoginID: request.AdminLoginID, MustChangePassword: request.InitialAdminMustChangePassword,
		CredentialDelivery: tenantprovisionmodel.CredentialUnavailableResetRequired,
	}

	tx, err := store.runtime.DB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	var identityReceipt identitysdk.TenantIdentityBootstrapReceipt
	committed := false
	completionAttempted := false
	defer func() {
		if committed {
			return
		}
		_ = tx.Rollback()
		if identityReceipt.ReceiptID == "" || completionAttempted {
			return
		}
		completionAttempted = true
		completionErr := store.bootstrap.CompleteTenantIdentityBootstrap(context.WithoutCancel(ctx), identitysdk.TenantIdentityBootstrapCompletion{
			TenantID: identityReceipt.TenantID, ReceiptID: identityReceipt.ReceiptID,
			Outcome: identitysdk.TenantIdentityBootstrapTransactionRolledBack,
		})
		if completionErr != nil && err == nil {
			err = completionErr
			result = tenantprovisionmodel.Result{}
		}
	}()

	installationIdentity := ""
	if initialize {
		installationIdentity, err = store.runtime.InstallationIdentity(ctx)
		if err != nil {
			return tenantprovisionmodel.Result{}, err
		}
	}
	if err = store.insertRuntimeTenant(ctx, tx, request, result, installationIdentity); err != nil {
		return store.afterFailedInsert(ctx, request, fingerprint, err)
	}
	identityReceipt, err = store.bootstrap.BootstrapTenantIdentity(ctx, identitysdk.TenantIdentityBootstrapRequest{
		ContractVersion: identitysdk.TenantIdentityBootstrapContractVersion,
		ContractHash:    identitysdk.TenantIdentityBootstrapContractHash,
		InvocationID:    request.RequestID, TenantID: result.TenantID,
		CompanyID: result.CompanyID, CompanyCode: request.TenantCode + "-company", CompanyName: request.TenantName,
		InitialAdminUserID: result.InitialAdminUserID, InitialAdminLoginID: request.AdminLoginID, InitialAdminName: request.AdminName,
		// Runtime generates a one-time secret for Identity's closed bootstrap
		// transaction. It is never authored in model.json or retained in project
		// metadata; only the post-commit credential claim can disclose it.
		InitialAdminPassword: request.InitialAdminPassword,
	}, identitysdk.EmbeddedTransaction{Executor: tx, TenantProvisionFailures: store.identityFailureInjector()})
	if err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if err = validateIdentityReceipt(result, request.RequestID, store.rolePolicy, identityReceipt); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if err = store.provisionAcceptanceFixtures(ctx, tx, result.TenantID); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	result.AdminLoginID = identityReceipt.InitialAdminLoginID
	if err = store.insertApplicationBootstrap(ctx, tx, request.ApplicationBootstrap, result); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if store.publishIntegrationEventMappings != nil {
		if err = store.publishIntegrationEventMappings(metadatamodulehost.WithExecutor(ctx, tx), result.TenantID); err != nil {
			return tenantprovisionmodel.Result{}, err
		}
	}
	if err = store.insertConfigurationAndReceipt(ctx, tx, request, result, identityReceipt, fingerprint); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	if initialize && store.stageInitialTenantCredential != nil {
		credential := result
		credential.InitialPassword = request.InitialAdminPassword
		if err = store.stageInitialTenantCredential(ctx, credential); err != nil {
			return tenantprovisionmodel.Result{}, fmt.Errorf("stage initial Tenant credential: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return tenantprovisionmodel.Result{}, err
	}
	committed = true
	completionAttempted = true
	if err = store.bootstrap.CompleteTenantIdentityBootstrap(context.WithoutCancel(ctx), identitysdk.TenantIdentityBootstrapCompletion{
		TenantID: identityReceipt.TenantID, ReceiptID: identityReceipt.ReceiptID,
		Outcome: identitysdk.TenantIdentityBootstrapTransactionCommitted,
	}); err != nil {
		return result, nil
	}
	credential, err := store.bootstrap.ClaimTenantIdentityBootstrapCredential(ctx, identitysdk.TenantIdentityBootstrapCredentialClaim{
		TenantID: identityReceipt.TenantID, ReceiptID: identityReceipt.ReceiptID,
	})
	if err != nil {
		return result, nil
	}
	if credential.MustChangePassword != request.InitialAdminMustChangePassword {
		credential.InitialPassword = ""
		return result, fmt.Errorf("Identity initial credential rotation policy does not match Runtime configuration")
	}
	result.AdminLoginID = credential.LoginID
	result.InitialPassword = credential.InitialPassword
	result.MustChangePassword = credential.MustChangePassword
	result.CredentialDelivery = tenantprovisionmodel.CredentialDelivered
	return result, nil
}

func (store *TenantProvisionStore) provisionAcceptanceFixtures(ctx context.Context, tx *sql.Tx, tenantID string) error {
	if !store.acceptanceFixturesConfigured {
		return nil
	}
	if store.acceptanceFixtureProvisioner == nil {
		return fmt.Errorf("embedded Identity does not provide development identity provisioning")
	}
	request := store.acceptanceFixtureRequest
	request.TenantID = tenantID
	if err := store.acceptanceFixtureProvisioner.ProvisionTenantAcceptanceFixtures(ctx, request, identitysdk.EmbeddedTransaction{Executor: tx}); err != nil {
		return fmt.Errorf("provision development identities: %w", err)
	}
	return nil
}

func validateIdentityReceipt(result tenantprovisionmodel.Result, invocationID string, rolePolicy TenantBootstrapRolePolicyEvidence, receipt identitysdk.TenantIdentityBootstrapReceipt) error {
	if receipt.ContractVersion != identitysdk.TenantIdentityBootstrapContractVersion || receipt.ContractHash != identitysdk.TenantIdentityBootstrapContractHash {
		return fmt.Errorf("Identity tenant bootstrap returned an invalid contract receipt")
	}
	if receipt.InvocationID != invocationID || receipt.TenantID != result.TenantID || receipt.CompanyID != result.CompanyID || receipt.InitialAdminUserID != result.InitialAdminUserID || strings.TrimSpace(receipt.ReceiptID) == "" || strings.TrimSpace(receipt.InitialAdminLoginID) == "" {
		return fmt.Errorf("Identity tenant bootstrap returned an invalid authority receipt")
	}
	if rolePolicy.RoleCatalogSHA256 == "" || receipt.RoleCatalogSHA256 != rolePolicy.RoleCatalogSHA256 {
		return fmt.Errorf("Identity tenant bootstrap returned a role catalog digest that does not match the catalog sent by Runtime")
	}
	if rolePolicy.InitialTenantAdministratorRoleKey == "" || receipt.InitialTenantAdministratorRoleKey != rolePolicy.InitialTenantAdministratorRoleKey {
		return fmt.Errorf("Identity tenant bootstrap returned an initial administrator role that does not match the catalog sent by Runtime")
	}
	return nil
}

func (store *TenantProvisionStore) validateApplicationBootstrapRequest(input map[string]any) error {
	if store.participant == nil {
		if len(input) == 0 {
			return nil
		}
		return tenantprovisionmodel.ErrInvalid
	}
	descriptor := store.participant.Descriptor()
	if err := descriptor.Validate(); err != nil {
		return fmt.Errorf("tenant bootstrap participant: %w", err)
	}
	_, err := normalizeApplicationBootstrapInput(descriptor, input)
	if err != nil {
		return tenantprovisionmodel.ErrInvalid
	}
	return nil
}

func (store *TenantProvisionStore) insertApplicationBootstrap(ctx context.Context, tx *sql.Tx, input map[string]any, result tenantprovisionmodel.Result) error {
	if store.participant == nil {
		return nil
	}
	descriptor := store.participant.Descriptor()
	normalizedInput, err := normalizeApplicationBootstrapInput(descriptor, input)
	if err != nil {
		return tenantprovisionmodel.ErrInvalid
	}
	records, err := store.participant.BuildTenantBootstrap(ctx, runtimeext.TenantBootstrapContext{
		TenantCode:         result.CanonicalCode,
		RootOrganizationID: result.CompanyID, InitialAdministratorUserID: result.InitialAdminUserID,
	}, normalizedInput)
	if err != nil {
		return fmt.Errorf("build application Tenant bootstrap: %w", err)
	}
	capabilities := make(map[string]runtimeext.TenantBootstrapRecordCapability, len(descriptor.Records))
	for _, capability := range descriptor.Records {
		capabilities[strings.TrimSpace(capability.Key)] = capability
	}
	objects := make(map[string]definitionmodel.ObjectSchema, len(store.model.Objects))
	for _, object := range store.model.Objects {
		objects[strings.TrimSpace(object.Key)] = object
	}
	if len(records) != len(capabilities) {
		return fmt.Errorf("application Tenant bootstrap must return exactly one record per capability")
	}
	seen := map[string]bool{}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	nowMillis := timevalue.Millis(now)
	for _, record := range records {
		capabilityKey := strings.TrimSpace(record.CapabilityKey)
		capability, found := capabilities[capabilityKey]
		if !found || seen[capabilityKey] {
			return fmt.Errorf("application Tenant bootstrap returned an undeclared record capability")
		}
		seen[capabilityKey] = true
		object, found := objects[strings.TrimSpace(capability.ObjectKey)]
		if !found {
			return fmt.Errorf("application Tenant bootstrap object %q is unavailable", capability.ObjectKey)
		}
		allowed := map[string]bool{}
		for _, field := range capability.Fields {
			allowed[strings.TrimSpace(field)] = true
		}
		fields := map[string]definitionmodel.FieldSchema{}
		for _, field := range object.Fields {
			fields[field.Key] = field
		}
		recordID, identityErr := stableApplicationBootstrapRecordID(result.TenantID, capabilityKey, object.Key)
		if identityErr != nil {
			return fmt.Errorf("derive application Tenant bootstrap record identity: %w", identityErr)
		}
		columns := []string{"tenant_id", recordschema.EntityIDColumn(object.Key), "owner_org_id", "created_at", "updated_at"}
		values := []any{result.TenantID, recordID, result.CompanyID, nowMillis, nowMillis}
		rawData := make(map[string]any, len(record.Data))
		keys := make([]string, 0, len(record.Data))
		for key := range record.Data {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			_, fieldFound := fields[key]
			if !allowed[key] || !fieldFound {
				return fmt.Errorf("application Tenant bootstrap returned an undeclared field")
			}
			rawData[key] = record.Data[key]
		}
		// Object defaults are model-owned static facts, not Handler-selected
		// fields. Apply them inside the provisioning transaction before the same
		// normalization and validation used for ordinary record creation.
		recordpolicy.RecordApplyFieldDefaults(object, rawData)
		keys = keys[:0]
		for key := range rawData {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		normalizedData := map[string]any{}
		for _, key := range keys {
			field, fieldFound := fields[key]
			if !fieldFound {
				return fmt.Errorf("application Tenant bootstrap defaulted an unknown field")
			}
			value, normalizeErr := recordvalidation.RecordNormalizeFieldValue(field, rawData[key])
			if normalizeErr != nil {
				return tenantprovisionmodel.ErrInvalid
			}
			normalizedData[key] = value
			columns, values = append(columns, key), append(values, recordpersistence.RecordDatabaseFieldValue(store.runtime.RuntimeProfile(), field, value))
		}
		if err := recordvalidation.RecordValidateData(object, normalizedData, false); err != nil {
			return tenantprovisionmodel.ErrInvalid
		}
		if err := insert(ctx, tx, query.NewInsertBuilder(store.runtime.RuntimeRenderer(), object.Key).Columns(columns...).Values(values...)); err != nil {
			return fmt.Errorf("insert application Tenant bootstrap record %q: %w", capabilityKey, err)
		}
		if err := store.inject(FailureAfterApplicationBootstrapRecord + capabilityKey); err != nil {
			return err
		}
	}
	return store.inject(FailureAfterApplicationBootstrap)
}

func normalizeApplicationBootstrapInput(descriptor runtimeext.TenantBootstrapDescriptor, input map[string]any) (map[string]any, error) {
	fields := make(map[string]runtimeext.TenantBootstrapInputField, len(descriptor.InputFields))
	result := make(map[string]any, len(descriptor.InputFields))
	for _, field := range descriptor.InputFields {
		key := strings.TrimSpace(field.Key)
		fields[key] = field
		if field.Default != nil {
			normalized, err := runtimeext.NormalizeTenantBootstrapInputValue(field, field.Default)
			if err != nil {
				return nil, fmt.Errorf("application bootstrap input default is invalid")
			}
			result[key] = normalized
		}
	}
	for key, value := range input {
		field, found := fields[key]
		if !found {
			return nil, fmt.Errorf("invalid application bootstrap input")
		}
		normalized, err := runtimeext.NormalizeTenantBootstrapInputValue(field, value)
		if err != nil {
			return nil, fmt.Errorf("invalid application bootstrap input")
		}
		result[key] = normalized
	}
	for key, field := range fields {
		value, found := result[key]
		if field.Required && (!found || value == nil) {
			return nil, fmt.Errorf("required application bootstrap input is missing")
		}
	}
	return result, nil
}

func stableApplicationBootstrapRecordID(tenantID, capabilityKey, objectKey string) (string, error) {
	return entityid.Derive("rec", "runtime.application-tenant-bootstrap", tenantID, capabilityKey, objectKey)
}

func (store *TenantProvisionStore) insertRuntimeTenant(ctx context.Context, tx *sql.Tx, request tenantprovisionmodel.Request, result tenantprovisionmodel.Result, installationIdentity string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	nowMillis := timevalue.Millis(now)
	var initialIdentity any
	if installationIdentity != "" {
		initialIdentity = installationIdentity
	}
	if err := insert(ctx, tx, query.NewInsertBuilder(store.runtime.RuntimeRenderer(), "_tenants").
		Columns(
			"tenant_id", "canonical_code", "name", "status", "initial_installation_identity", "revision", "created_at", "updated_at",
		).
		Values(
			result.TenantID, result.CanonicalCode, request.TenantName, "active", initialIdentity, 1, nowMillis, nowMillis,
		)); err != nil {
		return err
	}
	return store.inject(FailureAfterTenant)
}

func (store *TenantProvisionStore) insertConfigurationAndReceipt(ctx context.Context, tx *sql.Tx, request tenantprovisionmodel.Request, result tenantprovisionmodel.Result, identityReceipt identitysdk.TenantIdentityBootstrapReceipt, fingerprint string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := store.inject(FailureAfterTenantConfiguration); err != nil {
		return err
	}
	resultJSON, metadataJSON, relatedIDsJSON, evidenceJSON, err := tenantProvisioningOperationJSON(result, identityReceipt)
	if err != nil {
		return err
	}
	operationID, err := tenantProvisioningOperationID(request.RequestID)
	if err != nil {
		return err
	}
	inserted, err := sharedoperation.NewSQLStore(store.runtime.DB(), store.runtime.RuntimeRenderer()).InsertRecord(
		sharedoperation.WithExecutor(ctx, tx),
		sharedoperation.Record{
			OperationID: operationID, SystemPurpose: tenantProvisioningPurpose, Owner: tenantProvisioningOwner, Kind: tenantProvisioningKind,
			ActionKey: tenantProvisioningAction, ResourceType: "tenant", ResourceID: result.TenantID, IdempotencyKey: request.RequestID,
			RequestFingerprint: fingerprint, RequestedBy: result.InitialAdminUserID, Reason: request.TenantName, Reference: result.CanonicalCode,
			Status: "succeeded", StatusURL: "/operations/" + operationID, ResultJSON: json.RawMessage(resultJSON), MetadataJSON: json.RawMessage(metadataJSON),
			RelatedIDsJSON: json.RawMessage(relatedIDsJSON), EvidenceJSON: json.RawMessage(evidenceJSON),
			CreatedAt: now, StartedAt: now, FinishedAt: now, UpdatedAt: now,
		},
	)
	if err != nil {
		return err
	}
	if !inserted {
		return fmt.Errorf("tenant provisioning receipt was not inserted")
	}
	return store.inject(FailureAfterReceipt)
}

func insert(ctx context.Context, tx *sql.Tx, builder *query.InsertBuilder) error {
	statement, arguments, err := builder.Build()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, statement, arguments...)
	return err
}

func (store *TenantProvisionStore) receipt(ctx context.Context, requestID, fingerprint string) (tenantprovisionmodel.Result, bool, error) {
	record, found, err := sharedoperation.NewSQLStore(store.runtime.DB(), store.runtime.RuntimeRenderer()).GetRecord(ctx, sharedoperation.RecordFilter{
		SystemPurpose: tenantProvisioningPurpose, Owner: tenantProvisioningOwner, Kind: tenantProvisioningKind,
		IdempotencyKey: strings.TrimSpace(requestID),
	})
	if err != nil || !found {
		return tenantprovisionmodel.Result{}, found, err
	}
	var result tenantprovisionmodel.Result
	if record.RequestFingerprint != fingerprint {
		return tenantprovisionmodel.Result{}, true, tenantprovisionmodel.ErrIdempotencyConflict
	}
	var storedResult tenantProvisioningOperationResult
	if err := database.UnmarshalTimeJSON(record.ResultJSON, &storedResult); err != nil {
		return tenantprovisionmodel.Result{}, true, tenantprovisionmodel.ErrIdentityUnavailable
	}
	result = tenantprovisionmodel.Result{
		TenantID: storedResult.TenantID, CompanyID: storedResult.CompanyID,
		InitialAdminUserID: storedResult.InitialAdminUserID, CanonicalCode: storedResult.CanonicalCode,
		AdminLoginID: storedResult.AdminLoginID, MustChangePassword: storedResult.MustChangePassword,
	}
	return result, true, nil
}

func tenantProvisioningOperationID(requestID string) (string, error) {
	digest := sha256.Sum256([]byte("domainry-runtime/tenant-provisioning-operation/v1\x00" + strings.TrimSpace(requestID)))
	return entityid.Derive("op", "runtime.tenant-provisioning", hex.EncodeToString(digest[:]))
}

type tenantProvisioningOperationResult struct {
	TenantID           string `json:"tenant_id"`
	CompanyID          string `json:"company_id"`
	InitialAdminUserID string `json:"initial_admin_user_id"`
	CanonicalCode      string `json:"canonical_code"`
	AdminLoginID       string `json:"admin_login_id"`
	MustChangePassword bool   `json:"must_change_password"`
}

func tenantProvisioningOperationJSON(result tenantprovisionmodel.Result, receipt identitysdk.TenantIdentityBootstrapReceipt) (string, string, string, string, error) {
	resultValue := tenantProvisioningOperationResult{
		TenantID: result.TenantID, CompanyID: result.CompanyID,
		InitialAdminUserID: result.InitialAdminUserID, CanonicalCode: result.CanonicalCode,
		AdminLoginID: result.AdminLoginID, MustChangePassword: result.MustChangePassword,
	}
	metadataValue := struct {
		IdentityReceiptID       string `json:"identity_receipt_id"`
		IdentityContractVersion string `json:"identity_contract_version"`
		IdentityContractHash    string `json:"identity_contract_hash"`
	}{receipt.ReceiptID, receipt.ContractVersion, receipt.ContractHash}
	resultJSON, err := database.MarshalTimeJSON(resultValue)
	if err != nil {
		return "", "", "", "", err
	}
	metadataJSON, err := database.MarshalTimeJSON(metadataValue)
	if err != nil {
		return "", "", "", "", err
	}
	relatedIDs, _ := database.MarshalTimeJSON([]string{result.TenantID, result.CompanyID, result.InitialAdminUserID})
	evidence, _ := database.MarshalTimeJSON([]string{receipt.ReceiptID})
	return string(resultJSON), string(metadataJSON), string(relatedIDs), string(evidence), nil
}

func (store *TenantProvisionStore) afterFailedInsert(ctx context.Context, request tenantprovisionmodel.Request, fingerprint string, insertErr error) (tenantprovisionmodel.Result, error) {
	if replay, found, err := store.receipt(ctx, request.RequestID, fingerprint); found || err != nil {
		if err != nil {
			return tenantprovisionmodel.Result{}, err
		}
		replay.Replayed = true
		replay.CredentialDelivery = tenantprovisionmodel.CredentialUnavailableResetRequired
		return replay, nil
	}
	statement, arguments, err := query.NewSelectBuilder(store.runtime.RuntimeRenderer(), "_tenants").Columns("tenant_id").Where(query.Equal("canonical_code", request.TenantCode)).Build()
	if err == nil {
		var id string
		if scanErr := store.runtime.DB().QueryRowContext(ctx, statement, arguments...).Scan(&id); scanErr == nil && id != "" {
			return tenantprovisionmodel.Result{}, tenantprovisionmodel.ErrCodeConflict
		}
	}
	return tenantprovisionmodel.Result{}, insertErr
}

func (store *TenantProvisionStore) inject(point string) error {
	if store.failures == nil {
		return nil
	}
	return store.failures.Inject(point)
}

type identityFailureInjectorAdapter struct{ failures FailureInjector }

func (adapter identityFailureInjectorAdapter) InjectTenantProvisionFailure(point string) error {
	return adapter.failures.Inject(point)
}

func (store *TenantProvisionStore) identityFailureInjector() identitysdk.TenantProvisionFailureInjector {
	if store == nil || store.failures == nil {
		return nil
	}
	return identityFailureInjectorAdapter{failures: store.failures}
}

func requestFingerprint(request tenantprovisionmodel.Request, applicationInput []byte) string {
	payload := strings.Join([]string{request.TenantCode, request.TenantName, request.AdminLoginID, request.AdminName, request.InitialAdminPassword, fmt.Sprintf("must_change_password=%t", request.InitialAdminMustChangePassword), string(applicationInput)}, "\x00")
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

func randomID(prefix string) (string, error) {
	value, err := entityid.New(prefix)
	if err != nil {
		return "", fmt.Errorf("generate tenant provisioning identity: %w", err)
	}
	return value, nil
}

func randomInitialAdministratorPassword() (string, error) {
	random := make([]byte, 18)
	if _, err := rand.Read(random); err != nil {
		return "", fmt.Errorf("generate initial administrator credential: %w", err)
	}
	return "Aa1!" + hex.EncodeToString(random), nil
}
