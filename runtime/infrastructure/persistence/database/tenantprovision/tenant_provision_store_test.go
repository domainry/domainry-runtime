package tenantprovision

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	metadatamodulehost "github.com/domainry/domainry-metadata-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

type identityBootstrapProbe struct {
	db                     *sql.DB
	rolePolicy             TenantBootstrapRolePolicyEvidence
	request                identitysdk.TenantIdentityBootstrapRequest
	receipt                identitysdk.TenantIdentityBootstrapReceipt
	completions            []identitysdk.TenantIdentityBootstrapCompletion
	credential             identitysdk.TenantIdentityBootstrapOneTimeCredential
	fixtureCalls           int
	fixtureRequest         identitysdk.TenantAcceptanceFixtureRequest
	fixtureUsesTransaction bool
	fixtureErr             error
	pending                bool
	claimed                bool
	completionErr          error
	claimErr               error
}

func (*identityBootstrapProbe) BindBootstrapProjectRoleCatalog(context.Context, identitysdk.ProjectRoleCatalog) error {
	return nil
}

func (*identityBootstrapProbe) BindOperationsPersistence() error { return nil }

func (probe *identityBootstrapProbe) BootstrapTenantIdentity(ctx context.Context, request identitysdk.TenantIdentityBootstrapRequest, transaction identitysdk.EmbeddedTransaction) (identitysdk.TenantIdentityBootstrapReceipt, error) {
	tx, ok := transaction.Executor.(*sql.Tx)
	if !ok {
		return identitysdk.TenantIdentityBootstrapReceipt{}, errors.New("host transaction unavailable")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO "identity_provision_probe" ("tenant_id", "admin_login_id") VALUES (?, ?)`, request.TenantID, request.InitialAdminLoginID); err != nil {
		return identitysdk.TenantIdentityBootstrapReceipt{}, err
	}
	probe.request = request
	probe.pending = true
	probe.receipt = identitysdk.TenantIdentityBootstrapReceipt{
		ContractVersion: request.ContractVersion, ContractHash: request.ContractHash,
		ReceiptID: "identity-receipt-" + request.InvocationID, InvocationID: request.InvocationID,
		TenantID: request.TenantID, CompanyID: request.CompanyID,
		InitialAdminUserID: request.InitialAdminUserID, InitialAdminLoginID: request.InitialAdminLoginID,
		RoleCatalogSHA256:                 probe.rolePolicy.RoleCatalogSHA256,
		InitialTenantAdministratorRoleKey: probe.rolePolicy.InitialTenantAdministratorRoleKey,
	}
	return probe.receipt, nil
}

func (probe *identityBootstrapProbe) CompleteTenantIdentityBootstrap(ctx context.Context, completion identitysdk.TenantIdentityBootstrapCompletion) error {
	probe.completions = append(probe.completions, completion)
	if completion.Outcome == identitysdk.TenantIdentityBootstrapTransactionRolledBack {
		probe.pending = false
		return nil
	}
	if probe.completionErr != nil {
		return probe.completionErr
	}
	var count int
	if err := probe.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "identity_provision_probe" WHERE "tenant_id" = ?`, completion.TenantID).Scan(&count); err != nil || count != 1 {
		return errors.New("commit was not visible before completion")
	}
	return nil
}

func (probe *identityBootstrapProbe) ClaimTenantIdentityBootstrapCredential(context.Context, identitysdk.TenantIdentityBootstrapCredentialClaim) (identitysdk.TenantIdentityBootstrapOneTimeCredential, error) {
	if probe.claimErr != nil {
		return identitysdk.TenantIdentityBootstrapOneTimeCredential{}, probe.claimErr
	}
	if len(probe.completions) == 0 || probe.completions[len(probe.completions)-1].Outcome != identitysdk.TenantIdentityBootstrapTransactionCommitted {
		return identitysdk.TenantIdentityBootstrapOneTimeCredential{}, errors.New("completion required")
	}
	if !probe.pending || probe.claimed {
		return identitysdk.TenantIdentityBootstrapOneTimeCredential{}, errors.New("credential unavailable")
	}
	probe.claimed = true
	probe.pending = false
	return probe.credential, nil
}

func TestTenantInitializationPostCommitFailuresReturnCanonicalResetRequiredResult(t *testing.T) {
	for _, test := range []struct {
		name       string
		completion error
		claim      error
	}{
		{name: "completion", completion: errors.New("completion unavailable")},
		{name: "claim", claim: errors.New("claim unavailable")},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, probe := newTenantProvisionTestStore(t)
			probe.completionErr, probe.claimErr = test.completion, test.claim
			repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
			request := validTenantRequest("postcommit-" + test.name)
			result, err := repository.Initialize(t.Context(), request)
			if err != nil || result.TenantID == "" || result.CanonicalCode != request.TenantCode || result.InitialPassword != "" || result.CredentialDelivery != tenantprovisionmodel.CredentialUnavailableResetRequired {
				t.Fatalf("result=%+v error=%v", result, err)
			}
			if count := len(probe.completions); count != 1 {
				t.Fatalf("completion calls=%d", count)
			}
			replay, err := repository.Initialize(t.Context(), request)
			if err != nil || !replay.Replayed || replay.InitialPassword != "" || replay.CredentialDelivery != tenantprovisionmodel.CredentialUnavailableResetRequired || len(probe.completions) != 1 {
				t.Fatalf("replay=%+v completions=%d error=%v", replay, len(probe.completions), err)
			}
		})
	}
}

func (probe *identityBootstrapProbe) TenantAcceptanceFixtureProvisioner() identitysdk.EmbeddedTenantAcceptanceFixtureProvisioner {
	return probe
}

func (probe *identityBootstrapProbe) ProvisionTenantAcceptanceFixtures(_ context.Context, request identitysdk.TenantAcceptanceFixtureRequest, transaction identitysdk.EmbeddedTransaction) error {
	probe.fixtureCalls++
	probe.fixtureRequest = request
	_, probe.fixtureUsesTransaction = transaction.Executor.(*sql.Tx)
	return probe.fixtureErr
}

func (*identityBootstrapProbe) Close(context.Context) error { return nil }

var _ identitysdk.BootstrapBinding = (*identityBootstrapProbe)(nil)
var _ identitysdk.EmbeddedTenantAcceptanceFixtureProvisionerBinding = (*identityBootstrapProbe)(nil)

type failureInjectorFunc func(string) error

func (inject failureInjectorFunc) Inject(point string) error { return inject(point) }

type tenantBootstrapParticipantProbe struct {
	context runtimeext.TenantBootstrapContext
}

func (*tenantBootstrapParticipantProbe) Descriptor() runtimeext.TenantBootstrapDescriptor {
	descriptor := runtimeext.TenantBootstrapDescriptor{
		Key: "tenant_configuration", InputType: "example.bootstrap.TenantInput",
		ParticipantRevision: "revision-1",
		InputFields:         []runtimeext.TenantBootstrapInputField{{Key: "currency", Type: runtimeext.TenantBootstrapInputString, Required: true}},
		Records:             []runtimeext.TenantBootstrapRecordCapability{{Key: "root_configuration", ObjectKey: "tenant_configuration", Fields: []string{"currency"}}},
	}
	descriptor.InputContractSHA256 = descriptor.ComputedInputContractSHA256()
	return descriptor
}

func (probe *tenantBootstrapParticipantProbe) BuildTenantBootstrap(_ context.Context, context runtimeext.TenantBootstrapContext, input map[string]any) ([]runtimeext.TenantBootstrapRecord, error) {
	probe.context = context
	return []runtimeext.TenantBootstrapRecord{{CapabilityKey: "root_configuration", Data: map[string]any{"currency": input["currency"]}}}, nil
}

func TestTenantInitializationCompletesThenClaimsOnceAndReplayHasNoSecret(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	model := projectmodel.RuntimeModel{}
	repository := NewTenantInitializationStore(store, probe, model, probe.rolePolicy)
	request := validTenantRequest("bootstrap")
	result, err := repository.Initialize(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.InitialPassword != probe.credential.InitialPassword || !result.MustChangePassword || result.CredentialDelivery != tenantprovisionmodel.CredentialDelivered || !probe.claimed {
		t.Fatalf("result=%#v claimed=%t", result, probe.claimed)
	}
	if probe.fixtureCalls != 0 {
		t.Fatalf("Tenant bootstrap reached acceptance fixture provisioner %d times", probe.fixtureCalls)
	}
	if probe.request.ContractVersion != identitysdk.TenantIdentityBootstrapContractVersion || probe.request.ContractHash != identitysdk.TenantIdentityBootstrapContractHash {
		t.Fatalf("bootstrap contract=%q hash=%q", probe.request.ContractVersion, probe.request.ContractHash)
	}
	if probe.request.InitialAdminPassword != request.InitialAdminPassword {
		t.Fatal("Runtime did not preserve its configured initial administrator credential")
	}
	if len(probe.completions) != 1 || probe.completions[0].Outcome != identitysdk.TenantIdentityBootstrapTransactionCommitted {
		t.Fatalf("completions=%#v", probe.completions)
	}

	replay, err := repository.Initialize(t.Context(), request)
	if err != nil || !replay.Replayed || replay.InitialPassword != "" || replay.CredentialDelivery != tenantprovisionmodel.CredentialUnavailableResetRequired || replay.TenantID != result.TenantID {
		t.Fatalf("replay=%#v err=%v", replay, err)
	}
	encoded, err := json.Marshal(replay)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{result.TenantID, result.CompanyID, result.InitialAdminUserID, "tenant_id", "owner_org_id"} {
		if forbidden != "" && strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public result leaked %q: %s", forbidden, encoded)
		}
	}
	assertRowCount(t, store, "_tenants", 1)
	assertRowCount(t, store, tenantProvisioningReceiptTable, 1)
	var operationRows, legacyTables int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM _operations WHERE system_purpose = 'tenant_provisioning' AND owner = 'tenant' AND kind = 'tenant.provisioning'`).Scan(&operationRows); err != nil || operationRows != 1 {
		t.Fatalf("shared Tenant provisioning operations=%d err=%v", operationRows, err)
	}
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '_tenant_provisioning_receipts_v3'`).Scan(&legacyTables); err != nil || legacyTables != 0 {
		t.Fatalf("legacy Tenant provisioning receipt tables=%d err=%v", legacyTables, err)
	}
	var companyColumns int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_table_info('_tenants') WHERE name = 'company_organization_id'`).Scan(&companyColumns); err != nil || companyColumns != 0 {
		t.Fatalf("Tenant company authority columns=%d err=%v", companyColumns, err)
	}
	var commercialColumns int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM pragma_table_info('_tenants') WHERE name IN ('plan','included_user_limit','max_stores','billing_day','commercial_revision')`).Scan(&commercialColumns); err != nil || commercialColumns != 0 {
		t.Fatalf("Tenant commercial columns=%d err=%v", commercialColumns, err)
	}
}

func TestRemoteTenantProvisionGeneratesCredentialAfterReplayDetection(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	if _, err := repository.Initialize(t.Context(), validTenantRequest("initialize")); err != nil {
		t.Fatal(err)
	}

	probe.claimed = false
	request := validTenantRequest("remote-provision")
	request.TenantCode = "secondary"
	request.TenantName = "Secondary"
	request.AdminLoginID = "secondary@example.test"
	request.InitialAdminPassword = "caller-controlled-secret"
	request.InitialAdminMustChangePassword = false
	result, err := repository.Provision(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if probe.request.InitialAdminPassword == "" || probe.request.InitialAdminPassword == request.InitialAdminPassword {
		t.Fatal("remote Tenant provisioning did not replace the caller-controlled credential")
	}
	if !result.MustChangePassword || result.CredentialDelivery != tenantprovisionmodel.CredentialDelivered {
		t.Fatalf("result=%+v", result)
	}
	completionCount := len(probe.completions)
	request.InitialAdminPassword = "different-caller-secret"
	replay, err := repository.Provision(t.Context(), request)
	if err != nil || !replay.Replayed || replay.InitialPassword != "" || replay.CredentialDelivery != tenantprovisionmodel.CredentialUnavailableResetRequired {
		t.Fatalf("replay=%+v error=%v", replay, err)
	}
	if len(probe.completions) != completionCount {
		t.Fatal("idempotent replay invoked Identity again")
	}
}

func TestRemoteTenantProvisionHonorsConfiguredCredentialRotationPolicy(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	if _, err := repository.Initialize(t.Context(), validTenantRequest("initialize-rotation-policy")); err != nil {
		t.Fatal(err)
	}

	probe.claimed = false
	probe.credential.MustChangePassword = false
	repository.ConfigureRemoteInitialCredentialRotation(false)
	request := validTenantRequest("remote-no-rotation")
	request.TenantCode = "secondary-no-rotation"
	request.TenantName = "Secondary without rotation"
	request.AdminLoginID = "secondary-no-rotation@example.test"
	request.InitialAdminMustChangePassword = true
	result, err := repository.Provision(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if result.MustChangePassword || result.CredentialDelivery != tenantprovisionmodel.CredentialDelivered || result.InitialPassword == "" {
		t.Fatalf("result=%+v", result)
	}
}

func TestTenantProvisionPublishesIntegrationMappingsAtomically(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	initial, err := repository.Initialize(t.Context(), validTenantRequest("initialize-integration-mappings"))
	if err != nil {
		t.Fatal(err)
	}
	probe.claimed = false
	request := validTenantRequest("secondary-integration-mappings")
	request.TenantCode = "secondary"
	request.AdminLoginID = "secondary@example.test"
	publicationErr := errors.New("Integration rejected the snapshot")
	var scopes []string
	repository.ConfigureIntegrationEventMappingPublication(func(ctx context.Context, tenantID string) error {
		tx, ok := metadatamodulehost.ExecutorFromContext(ctx, nil).(*sql.Tx)
		if !ok || tx == nil || tenantID == initial.TenantID || tenantID != probe.request.TenantID {
			t.Fatalf("Integration was not bound to the new tenant transaction: tenant=%q", tenantID)
		}
		scopes = append(scopes, tenantID)
		return publicationErr
	})
	if _, err := repository.Provision(t.Context(), request); !errors.Is(err, publicationErr) {
		t.Fatalf("expected the Integration publication error, got %v", err)
	}
	for _, table := range []string{"_tenants", tenantProvisioningReceiptTable, "identity_provision_probe"} {
		assertRowCount(t, store, table, 1)
	}
	publicationErr = nil
	provisioned, err := repository.Provision(t.Context(), request)
	if err != nil || len(scopes) != 2 || scopes[1] != provisioned.TenantID {
		t.Fatalf("retry tenant=%q scopes=%v error=%v", provisioned.TenantID, scopes, err)
	}
	replay, err := repository.Provision(t.Context(), request)
	if err != nil || !replay.Replayed || replay.TenantID != provisioned.TenantID || len(scopes) != 2 {
		t.Fatalf("replay tenant=%q scopes=%v error=%v", replay.TenantID, scopes, err)
	}
}

func TestTenantInitializationProvisionsConfiguredAcceptanceFixturesInHostTransaction(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	fixtures := identitysdk.TenantAcceptanceFixtureRequest{Actors: []identitysdk.TenantAcceptanceActor{{
		ID: "evaluator", LoginID: "evaluator@example.test", Name: "Evaluator", RoleKey: "crm_acceptance_admin", InitialPassword: "EvaluationOnly1!",
	}}}
	repository := NewTenantInitializationStoreWithParticipantAndAcceptanceFixtures(store, probe, projectmodel.RuntimeModel{}, nil, fixtures, probe.rolePolicy)
	result, err := repository.Initialize(t.Context(), validTenantRequest("acceptance-fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	if probe.fixtureCalls != 1 || !probe.fixtureUsesTransaction || probe.fixtureRequest.TenantID != result.TenantID || !reflect.DeepEqual(probe.fixtureRequest.Actors, fixtures.Actors) {
		t.Fatalf("calls=%d transaction=%t request=%+v result=%+v", probe.fixtureCalls, probe.fixtureUsesTransaction, probe.fixtureRequest, result)
	}
}

func TestTenantInitializationRollsBackWhenConfiguredAcceptanceFixturesFail(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	probe.fixtureErr = errors.New("fixture rejected")
	repository := NewTenantInitializationStoreWithParticipantAndAcceptanceFixtures(store, probe, projectmodel.RuntimeModel{}, nil, identitysdk.TenantAcceptanceFixtureRequest{
		Actors: []identitysdk.TenantAcceptanceActor{{ID: "evaluator", LoginID: "evaluator@example.test", Name: "Evaluator", RoleKey: "crm_acceptance_admin", InitialPassword: "EvaluationOnly1!"}},
	}, probe.rolePolicy)
	if _, err := repository.Initialize(t.Context(), validTenantRequest("acceptance-fixture-rollback")); err == nil || !strings.Contains(err.Error(), "provision development identities") {
		t.Fatalf("error=%v", err)
	}
	for _, table := range []string{"_tenants", tenantProvisioningReceiptTable, "identity_provision_probe"} {
		assertRowCount(t, store, table, 0)
	}
	if len(probe.completions) != 1 || probe.completions[0].Outcome != identitysdk.TenantIdentityBootstrapTransactionRolledBack {
		t.Fatalf("Identity completions=%+v", probe.completions)
	}
}

func TestTenantBootstrapReceiptBindsRoleCatalogAndAdministratorEvidence(t *testing.T) {
	result := tenantprovisionmodel.Result{TenantID: "tenant", CompanyID: "company", InitialAdminUserID: "user"}
	rolePolicy := tenantBootstrapRolePolicyForTest(t)
	receipt := identitysdk.TenantIdentityBootstrapReceipt{
		ContractVersion: identitysdk.TenantIdentityBootstrapContractVersion,
		ContractHash:    identitysdk.TenantIdentityBootstrapContractHash,
		ReceiptID:       "receipt", InvocationID: "invocation", TenantID: result.TenantID,
		CompanyID:          result.CompanyID,
		InitialAdminUserID: result.InitialAdminUserID, InitialAdminLoginID: "admin@example.test",
		RoleCatalogSHA256:                 rolePolicy.RoleCatalogSHA256,
		InitialTenantAdministratorRoleKey: rolePolicy.InitialTenantAdministratorRoleKey,
	}
	if err := validateIdentityReceipt(result, receipt.InvocationID, rolePolicy, receipt); err != nil {
		t.Fatalf("valid role-policy receipt rejected: %v", err)
	}
	for name, mutate := range map[string]func(*identitysdk.TenantIdentityBootstrapReceipt){
		"missing catalog digest": func(value *identitysdk.TenantIdentityBootstrapReceipt) { value.RoleCatalogSHA256 = "" },
		"wrong catalog digest": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.RoleCatalogSHA256 = strings.Repeat("b", 64)
		},
		"catalog digest whitespace": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.RoleCatalogSHA256 = " " + value.RoleCatalogSHA256
		},
		"invalid catalog digest": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.RoleCatalogSHA256 = strings.Repeat("z", 64)
		},
		"missing administrator": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.InitialTenantAdministratorRoleKey = ""
		},
		"wrong administrator": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.InitialTenantAdministratorRoleKey = "sales_rep"
		},
		"administrator whitespace": func(value *identitysdk.TenantIdentityBootstrapReceipt) {
			value.InitialTenantAdministratorRoleKey += " "
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate := receipt
			mutate(&candidate)
			if err := validateIdentityReceipt(result, receipt.InvocationID, rolePolicy, candidate); err == nil {
				t.Fatalf("invalid role-policy receipt accepted: %#v", candidate)
			}
		})
	}
	if err := validateIdentityReceipt(result, receipt.InvocationID, TenantBootstrapRolePolicyEvidence{}, receipt); err == nil {
		t.Fatal("receipt accepted without host-side role-policy evidence")
	}
}

func TestTenantInitializationRollbackCompletesAndLeavesNoAuthorityRows(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	repository.failures = NewAcceptanceFailureInjector(FailureAfterTenantConfiguration)
	result, err := repository.Initialize(t.Context(), validTenantRequest("rollback"))
	if !errors.Is(err, tenantprovisionmodel.ErrAcceptanceFailure) || !reflect.DeepEqual(result, tenantprovisionmodel.Result{}) {
		t.Fatalf("result=%#v err=%v", result, err)
	}
	if len(probe.completions) != 1 || probe.completions[0].Outcome != identitysdk.TenantIdentityBootstrapTransactionRolledBack || probe.pending || probe.claimed {
		t.Fatalf("completions=%#v pending=%t claimed=%t", probe.completions, probe.pending, probe.claimed)
	}
	for _, table := range []string{"_tenants", tenantProvisioningReceiptTable, "identity_provision_probe"} {
		assertRowCount(t, store, table, 0)
	}
}

func TestTenantInitializationRequiresStagingBeforeCommit(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	repository := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy)
	request := validTenantRequest("staged")
	unavailable := errors.New("private credential store unavailable")
	repository.ConfigureInitialTenantCredentialStaging(func(context.Context, tenantprovisionmodel.Result) error {
		return unavailable
	})
	if _, err := repository.Initialize(t.Context(), request); !errors.Is(err, unavailable) {
		t.Fatalf("stage failure returned %v", err)
	}
	for _, table := range []string{"_tenants", tenantProvisioningReceiptTable, "identity_provision_probe"} {
		assertRowCount(t, store, table, 0)
	}
	if len(probe.completions) != 1 || probe.completions[0].Outcome != identitysdk.TenantIdentityBootstrapTransactionRolledBack {
		t.Fatal("failed staging did not roll back Identity initialization")
	}

	var staged tenantprovisionmodel.Result
	repository.ConfigureInitialTenantCredentialStaging(func(_ context.Context, candidate tenantprovisionmodel.Result) error {
		if len(probe.completions) != 1 {
			t.Error("staging ran after Identity completion")
		}
		staged = candidate
		return nil
	})
	probe.claimErr = errors.New("Identity unavailable after commit")
	result, err := repository.Initialize(t.Context(), request)
	if err != nil || result.TenantID == "" || result.InitialPassword != "" {
		t.Fatal("expected a committed Tenant and a private staged credential")
	}
	assertRowCount(t, store, "_tenants", 1)
	if staged.TenantID != result.TenantID || staged.CanonicalCode != request.TenantCode ||
		staged.AdminLoginID != probe.request.InitialAdminLoginID ||
		staged.InitialPassword != request.InitialAdminPassword || !staged.MustChangePassword {
		t.Fatal("staged credential does not match the committed Tenant")
	}
}

func TestTenantBootstrapParticipantCreatesRootOwnedAggregateInHostTransaction(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TABLE "tenant_configuration" ("id" INTEGER PRIMARY KEY AUTOINCREMENT,"tenant_id" TEXT NOT NULL,"tenant_configuration_id" TEXT NOT NULL UNIQUE,"owner_org_id" TEXT NOT NULL,"created_at" BIGINT NOT NULL,"updated_at" BIGINT NOT NULL,"currency" TEXT NOT NULL,"label" TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	participant := &tenantBootstrapParticipantProbe{}
	model := projectmodel.RuntimeModel{Objects: []definitionmodel.ObjectSchema{{Key: "tenant_configuration", Fields: []definitionmodel.FieldSchema{{Key: "currency", Type: "text", Required: true}, {Key: "label", Type: "text", Required: true, DefaultValue: "Default Tenant"}}}}}
	request := validTenantRequest("participant")
	request.ApplicationBootstrap = map[string]any{"currency": "CNY"}
	result, err := NewTenantInitializationStoreWithParticipant(store, probe, model, participant, probe.rolePolicy).Initialize(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if participant.context.TenantCode != result.CanonicalCode || participant.context.RootOrganizationID != result.CompanyID || participant.context.InitialAdministratorUserID != result.InitialAdminUserID {
		t.Fatalf("participant context=%+v result=%+v", participant.context, result)
	}
	var tenantID, ownerID, currency, label string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT "tenant_id","owner_org_id","currency","label" FROM "tenant_configuration"`).Scan(&tenantID, &ownerID, &currency, &label); err != nil {
		t.Fatal(err)
	}
	if tenantID != result.TenantID || ownerID != result.CompanyID || currency != "CNY" || label != "Default Tenant" {
		t.Fatalf("aggregate tenant=%q owner=%q currency=%q label=%q", tenantID, ownerID, currency, label)
	}
	request.RequestID = "participant-unknown"
	request.TenantCode = "other"
	request.ApplicationBootstrap["object_key"] = "users"
	if _, err := NewTenantInitializationStoreWithParticipant(store, probe, model, participant, probe.rolePolicy).Provision(t.Context(), request); !errors.Is(err, tenantprovisionmodel.ErrInvalid) {
		t.Fatalf("browser-selected bootstrap shape error=%v", err)
	}
}

func TestTenantBootstrapInputRequiresParticipantAndPerRecordFailureRollsBackEverything(t *testing.T) {
	store, probe := newTenantProvisionTestStore(t)
	request := validTenantRequest("missing-participant")
	request.ApplicationBootstrap = map[string]any{"currency": "CNY"}
	if _, err := NewTenantInitializationStore(store, probe, projectmodel.RuntimeModel{}, probe.rolePolicy).Initialize(t.Context(), request); !errors.Is(err, tenantprovisionmodel.ErrInvalid) {
		t.Fatalf("missing participant error=%v", err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TABLE "tenant_configuration" ("id" INTEGER PRIMARY KEY AUTOINCREMENT,"tenant_id" TEXT NOT NULL,"tenant_configuration_id" TEXT NOT NULL UNIQUE,"owner_org_id" TEXT NOT NULL,"created_at" BIGINT NOT NULL,"updated_at" BIGINT NOT NULL,"currency" TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	participant := &tenantBootstrapParticipantProbe{}
	model := projectmodel.RuntimeModel{Objects: []definitionmodel.ObjectSchema{{Key: "tenant_configuration", Fields: []definitionmodel.FieldSchema{{Key: "currency", Type: "text", Required: true}}}}}
	repository := NewTenantInitializationStoreWithParticipant(store, probe, model, participant, probe.rolePolicy)
	repository.failures = NewAcceptanceFailureInjector(FailureAfterApplicationBootstrapRecord + "root_configuration")
	request.RequestID, request.TenantCode = "participant-rollback", "participant-rollback"
	if _, err := repository.Initialize(t.Context(), request); !errors.Is(err, tenantprovisionmodel.ErrAcceptanceFailure) {
		t.Fatalf("per-record failure=%v", err)
	}
	for _, table := range []string{"_tenants", tenantProvisioningReceiptTable, "tenant_configuration", "identity_provision_probe"} {
		assertRowCount(t, store, table, 0)
	}
	if len(probe.completions) != 1 || probe.completions[0].Outcome != identitysdk.TenantIdentityBootstrapTransactionRolledBack {
		t.Fatalf("Identity completions=%+v", probe.completions)
	}
}

func newTenantProvisionTestStore(t *testing.T) (*database.RuntimeStore, *identityBootstrapProbe) {
	t.Helper()
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "tenant.db"), IntegrationSecretKey: "tenant-provisioning-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseContext(t.Context()) })
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TABLE "identity_provision_probe" ("tenant_id" TEXT PRIMARY KEY, "admin_login_id" TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	probe := &identityBootstrapProbe{db: store.DB(), rolePolicy: tenantBootstrapRolePolicyForTest(t), credential: identitysdk.TenantIdentityBootstrapOneTimeCredential{
		LoginID: "owner@example.test", InitialPassword: "GeneratedOneTime1!", MustChangePassword: true,
	}}
	return store, probe
}

func tenantBootstrapRolePolicyForTest(t *testing.T) TenantBootstrapRolePolicyEvidence {
	t.Helper()
	policy, err := NewTenantBootstrapRolePolicyEvidence(identitysdk.ProjectRoleCatalog{
		SourceOwner:                       "application:runtime",
		InitialTenantAdministratorRoleKey: "crm_acceptance_admin",
		Roles: []identitysdk.ProjectRoleDefinition{{
			Key: "crm_acceptance_admin", Name: "CRM acceptance administrator",
			Audience: "user", AssignmentMode: "manual",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return policy
}

func validTenantRequest(requestID string) tenantprovisionmodel.Request {
	return tenantprovisionmodel.Request{
		RequestID: requestID, TenantCode: "primary", TenantName: "Primary",
		AdminLoginID: "OWNER@EXAMPLE.TEST", AdminName: "Owner", InitialAdminPassword: "Domainry!123",
		InitialAdminMustChangePassword: true,
	}
}

func assertRowCount(t *testing.T, store *database.RuntimeStore, table string, want int) {
	t.Helper()
	var count int
	if err := store.DB().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+store.TableIdentifier(table)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != want {
		t.Fatalf("%s count=%d want=%d", table, count, want)
	}
}
