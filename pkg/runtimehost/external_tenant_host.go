package runtimehost

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/domainry/domainry-foundation/mutation"
	"sync"
	"time"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	tenantprovision "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
)

type runtimeExternalTenantHost struct {
	mu          sync.RWMutex
	database    *bootstrap.ProjectDatabase
	model       projectmodel.RuntimeModel
	participant runtimeext.TenantBootstrapParticipant
	configured  bool
}

func (host *runtimeExternalTenantHost) configure(model projectmodel.RuntimeModel, participant runtimeext.TenantBootstrapParticipant) {
	host.mu.Lock()
	defer host.mu.Unlock()
	host.model, host.participant, host.configured = model, participant, true
}

func (host *runtimeExternalTenantHost) CreateExternalTenant(ctx context.Context, request identitysdk.ExternalTenantCreate, transaction identitysdk.EmbeddedTransaction) error {
	host.mu.RLock()
	defer host.mu.RUnlock()
	if !host.configured {
		return fmt.Errorf("external Tenant bootstrap is not configured")
	}
	return tenantprovision.CreateExternalTenant(ctx, host.database, request, transaction, host.model, host.participant)
}

func (host *runtimeExternalTenantHost) InitializeExternalTenantApplication(ctx context.Context, request identitysdk.ExternalTenantCreate, transaction identitysdk.EmbeddedTransaction) error {
	host.mu.RLock()
	defer host.mu.RUnlock()
	if !host.configured {
		return fmt.Errorf("external Tenant bootstrap is not configured")
	}
	return tenantprovision.InitializeExternalTenantApplication(ctx, host.database, request, transaction, host.model, host.participant)
}

func (host *runtimeExternalTenantHost) ExternalTenantActive(ctx context.Context, tenantID string) (bool, error) {
	return tenantprovision.NewTenantAdministrationStore(host.database).TenantActive(ctx, tenantID)
}

var _ identitysdk.ExternalTenantHost = (*runtimeExternalTenantHost)(nil)

// The callback is database-only and may be retried in its entirety after a
// rolled-back uniqueness or transient transaction conflict. Unknown commit
// outcomes are returned, so the caller can retry using its persistent owner key.
func (host *runtimeExternalTenantHost) RunExternalTenantTransaction(ctx context.Context, apply func(context.Context, identitysdk.EmbeddedTransaction) error) error {
	if apply == nil {
		return fmt.Errorf("external Tenant transaction callback is required")
	}
	for attempt := 0; ; attempt++ {
		err := host.externalTransactionAttempt(ctx, apply)
		classified := mutation.TransactionError(err, "external_identity", "")
		conflict := mutation.ConstraintError(err, "external_identity", "", mutation.MutationConflictKind("unique"))
		if err == nil || attempt >= 7 || (!mutation.IsTransactionTransient(classified, "") && !mutation.IsMutationConflict(conflict, "")) {
			return err
		}
		timer := time.NewTimer(time.Duration(10*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func (host *runtimeExternalTenantHost) externalTransactionAttempt(ctx context.Context, apply func(context.Context, identitysdk.EmbeddedTransaction) error) error {
	tx, err := host.database.DB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := apply(ctx, identitysdk.EmbeddedTransaction{Executor: tx}); err != nil {
		return err
	}
	return tx.Commit()
}
