package record

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	persistencedriver "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/driver"
)

func invariantWriteTable(commits []transactionmodel.RecordMutationCommit) string {
	for _, commit := range commits {
		if commit.Object.HasRecordRetention() && deletesRelationTarget(commit) {
			return commit.Object.Key
		}
		for _, rule := range commit.Object.Validations {
			if strings.TrimSpace(rule.Type) == "temporal_exclusion" || rule.CrossRecordConstraint() {
				return commit.Object.Key
			}
		}
	}
	return ""
}

func (r RecordStore) reserveInvariantWrite(ctx context.Context, tx TransactionExecutor, tenantID, table string) error {
	profile, ok := r.store.RuntimeEngine.(persistencedriver.InvariantWriteProfile)
	if !ok {
		return fmt.Errorf("database cannot reserve invariant writes for %s", table)
	}
	return profile.ReserveInvariantWrite(ctx, tx, r.store.SQLRenderer, tenantID, table)
}

// The record owner may retry only before effects and before reading a
// snapshot. Never replay project code, an outer transaction or a commit.
func (r RecordStore) beginRecordMutationTx(ctx context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) (*sql.Tx, error) {
	table := invariantWriteTable(commits)
	if table == "" {
		return r.database().BeginTx(ctx, recordMutationTxOptions())
	}
	const maxAttempts = 3
	for attempt := 1; ; attempt++ {
		tx, err := r.database().BeginTx(ctx, recordMutationTxOptions())
		if err == nil {
			err = r.reserveInvariantWrite(ctx, tx, tenantID, table)
			if err == nil {
				return tx, nil
			}
			if rollbackErr := tx.Rollback(); rollbackErr != nil && ctx.Err() == nil {
				return nil, fmt.Errorf("rollback invariant write: %w (reservation: %v)", rollbackErr, err)
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if attempt == maxAttempts || !r.store.IsTransientError(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt) * 5 * time.Millisecond):
		}
	}
}
