package record

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	"github.com/domainry/domainry-foundation/mutation"
	ormdriver "github.com/domainry/domainry-orm/driver"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

func (r RecordStore) ApplyRecordMutationTx(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	return r.ApplyRecordMutationBatchTx(ctx, tx, tenantID, []transactionmodel.RecordMutationCommit{commit})
}

// ApplyRecordMutationBatchTx participates in the owning Action or Workflow
// transaction. On failure its owner must roll back, never retry a single row.
func (r RecordStore) ApplyRecordMutationBatchTx(ctx context.Context, tx TransactionExecutor, tenantID string, commits []transactionmodel.RecordMutationCommit) error {
	if len(commits) == 0 {
		return nil
	}
	tenantID, err := requireRecordTenantID(tenantID)
	if err != nil {
		return err
	}
	table := invariantWriteTable(commits)
	switch tx.(type) {
	case *sql.Tx, ormdriver.Transaction:
	default:
		for _, commit := range commits {
			if table != "" || len(commit.Object.ProjectRelations) != 0 {
				return fmt.Errorf("record invariants require a transaction")
			}
		}
	}
	if table != "" {
		if err := r.reserveInvariantWrite(ctx, tx, tenantID, table); err != nil {
			return database.MutationTransactionError(err, table, "")
		}
	}
	return r.applyRecordMutationBatchTx(ctx, tx, tenantID, commits)
}

// This is the single transaction boundary for record batches. The owner has
// already acquired any required write reservation before reading old links.
func (r RecordStore) applyRecordMutationBatchTx(ctx context.Context, tx TransactionExecutor, tenantID string, commits []transactionmodel.RecordMutationCommit) error {
	var targets aggregateTargets
	guards := relationChecks{repo: r}
	dictionaries := transactionDictionaries{store: r}
	for _, commit := range commits {
		if strings.TrimSpace(commit.Operation) == "conditional_update_many" {
			if rule, blocked := recordvalidation.RecordSetMutationBlocker(commit.Object); blocked {
				return mutation.PolicyConflict(recordvalidation.SetMutationUnsupportedCode, commit.Object.Key, commit.Record.RecordID, rule.Key)
			}
		}
		if err := guards.prepare(ctx, tx, tenantID, commit); err != nil {
			return database.MutationTransactionError(err, commit.Object.Key, "")
		}
		if err := r.collectAggregateTargets(ctx, tx, tenantID, commit, &targets); err != nil {
			return database.MutationTransactionError(err, commit.Object.Key, commit.Record.RecordID)
		}
	}
	for _, commit := range commits {
		if err := r.applyRecordMutationTx(ctx, tx, tenantID, commit, &dictionaries); err != nil {
			return database.MutationTransactionError(err, commit.Object.Key, commit.Record.RecordID)
		}
	}
	for _, target := range targets.ordered() {
		if err := r.checkAggregateTarget(ctx, tx, tenantID, target); err != nil {
			return database.MutationTransactionError(err, target.rule.Child, "")
		}
	}
	if err := guards.validate(ctx, tx, tenantID); err != nil {
		return database.MutationTransactionError(err, "", "")
	}
	// Domain-specific conflicts take precedence and omit private IDs.
	return r.checkProjectRelations(ctx, tx, tenantID, commits)
}

// ApplyAuditTx lets another owner adapter include explicit evidence in its
// transaction without exposing SQL to Domain/Application code.
func (r RecordStore) ApplyAuditTx(ctx context.Context, tx TransactionExecutor, event auditmodel.AuditEvent) error {
	return r.insertAuditEventTx(ctx, tx, event)
}
