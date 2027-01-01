package tenantprovision

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-orm/query"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

// InitializeExternalInstallation records technical installation authority without
// creating an account or promoting the first external user to administrator.
func InitializeExternalInstallation(ctx context.Context, store *database.RuntimeStore, configuredTenantID ...string) (Installation, error) {
	// The host has already selected the project's optional tables. Installing
	// the tenant must not expand that selection on first open or on restart.
	if err := store.EnsureRuntimeSchemaFor(ctx, store.RuntimeSchemaCapabilities()); err != nil {
		return Installation{}, err
	}
	if existing, found, err := LoadInstallation(ctx, store); err != nil || found {
		return existing, err
	}
	installationID, err := store.InstallationIdentity(ctx)
	if err != nil {
		return Installation{}, err
	}
	id := ""
	if len(configuredTenantID) > 0 {
		id = strings.TrimSpace(configuredTenantID[0])
	}
	if strings.EqualFold(id, "default") {
		return Installation{}, fmt.Errorf("external installation Tenant authority is invalid")
	}
	if id == "" {
		var err error
		id, err = randomID("ws")
		if err != nil {
			return Installation{}, err
		}
	}
	tx, err := store.DB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return Installation{}, err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	statement, arguments, err := query.NewInsertBuilder(store.RuntimeRenderer(), "_tenants").
		Columns("tenant_id", "canonical_code", "name", "status", "initial_installation_identity", "revision", "created_at", "updated_at").
		Values(id, id, "Installation", "active", installationID, 1, timevalue.Millis(now), timevalue.Millis(now)).Build()
	if err != nil {
		return Installation{}, err
	}
	if _, err := tx.ExecContext(ctx, statement, arguments...); err != nil {
		_ = tx.Rollback()
		if existing, found, readErr := LoadInstallation(ctx, store); readErr == nil && found {
			return existing, nil
		}
		return Installation{}, err
	}
	if err := tx.Commit(); err != nil {
		return Installation{}, err
	}
	return Installation{TenantID: id, InitializedAt: now}, nil
}

// CreateExternalTenant is the Runtime-owned part of a source module's
// transaction. Tenant ownership, identity projections and application roles
// are committed by that module in the same transaction.
func CreateExternalTenant(ctx context.Context, store *database.RuntimeStore, request identitysdk.ExternalTenantCreate, transaction identitysdk.EmbeddedTransaction, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant) error {
	tx, ok := transaction.Executor.(*sql.Tx)
	if !ok || tx == nil || strings.TrimSpace(request.TenantID) == "" || strings.EqualFold(request.TenantID, "default") || strings.TrimSpace(request.UserID) == "" || strings.TrimSpace(request.Name) == "" {
		return fmt.Errorf("external Tenant requires a transaction and verified identity")
	}
	provision := &TenantProvisionStore{runtime: store}
	result := tenantprovisionmodel.Result{TenantID: request.TenantID, CanonicalCode: request.TenantID, InitialAdminUserID: request.UserID}
	return provision.insertRuntimeTenant(ctx, tx, tenantprovisionmodel.Request{TenantName: request.Name}, result, "")
}

// InitializeExternalTenantApplication runs once per application assignment,
// including when the owner already has a personal Tenant from another app.
func InitializeExternalTenantApplication(ctx context.Context, store *database.RuntimeStore, request identitysdk.ExternalTenantCreate, transaction identitysdk.EmbeddedTransaction, model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant) error {
	tx, ok := transaction.Executor.(*sql.Tx)
	if !ok || tx == nil || strings.TrimSpace(request.TenantID) == "" || strings.TrimSpace(request.UserID) == "" {
		return fmt.Errorf("external application bootstrap requires transaction and owner")
	}
	provision := &TenantProvisionStore{runtime: store, model: model, participant: participant}
	if err := provision.validateApplicationBootstrapRequest(request.ApplicationBootstrap); err != nil {
		return err
	}
	return provision.insertApplicationBootstrap(ctx, tx, request.ApplicationBootstrap, tenantprovisionmodel.Result{TenantID: request.TenantID, CanonicalCode: request.TenantID, InitialAdminUserID: request.UserID})
}
