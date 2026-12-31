package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-orm/query"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

// Planning checks permissions and prepares any explicit clears. A child may
// still be inserted after the scan, or staged in the same Action. Validate
// both ends after all writes and before the owner commits the transaction.
func (r RecordStore) checkProjectRelations(ctx context.Context, tx TransactionExecutor, tenantID string, commits []transactionmodel.RecordMutationCommit) error {
	// Check inbound references first. A rejected delete must identify the
	// parent, never an unreadable child.
	for _, commit := range commits {
		if !deletesRelationTarget(commit) {
			continue
		}
		key, id := commit.Object.Key, commit.Record.RecordID
		if id == "" {
			id = commit.RecordID
		}
		for _, edge := range commit.Object.ProjectRelations {
			if edge.Target != key {
				continue
			}
			linked, err := r.liveRelationRow(ctx, tx, tenantID, edge.Source, edge.Field, id)
			if err != nil {
				return database.MutationTransactionError(err, key, id)
			}
			if linked {
				return mutation.PolicyConflict("backend.relation.delete_restricted", key, id, edge.Field)
			}
		}
	}
	required, err := finalRelationTargets(commits)
	if err != nil {
		return err
	}
	for _, ref := range required {
		exists, err := r.liveRelationRow(ctx, tx, tenantID, ref.object, recordBusinessIDColumn(ref.object), ref.id)
		if err != nil {
			return database.MutationTransactionError(err, ref.source, "")
		}
		if !exists {
			return mutation.PolicyConflict("backend.relation.record_missing", ref.source, "", ref.field)
		}
	}
	return nil
}

type relationTarget struct{ object, id string }
type requiredParent struct {
	relationTarget
	source, field string
}

func finalRelationTargets(commits []transactionmodel.RecordMutationCommit) ([]requiredParent, error) {
	// A batch may move a child more than once. Only the final value of
	// each written field needs a parent at commit time.
	type link struct{ object, id, field string }
	seen := make(map[link]bool)
	var required []requiredParent
	checked := make(map[relationTarget]bool)
	for i := len(commits) - 1; i >= 0; i-- {
		commit := commits[i]
		if len(commit.Object.ProjectRelations) == 0 {
			continue
		}
		key, id := commit.Object.Key, commit.Record.RecordID
		if id == "" {
			id = commit.RecordID
		}
		ids := commit.SetRecordIDs
		if len(ids) == 0 {
			ids = []string{id}
		}
		for _, edge := range commit.Object.ProjectRelations {
			if edge.Source != key {
				continue
			}
			value, written := commit.Record.Data[edge.Field]
			deleted := deletesRelationTarget(commit)
			if !written && !deleted {
				continue
			}
			final := false
			for _, row := range ids {
				field := link{key, row, edge.Field}
				if !seen[field] {
					seen[field] = true
					final = true
				}
			}
			if !final || deleted || value == nil || value == "" {
				continue
			}
			targetID, valid := value.(string)
			if !valid {
				return nil, fmt.Errorf("invalid relation value for %s.%s", key, edge.Field)
			}
			target := relationTarget{edge.Target, targetID}
			if checked[target] {
				continue
			}
			required = append(required, requiredParent{target, key, edge.Field})
			checked[target] = true
		}
	}
	return required, nil
}

func deletesRelationTarget(commit transactionmodel.RecordMutationCommit) bool {
	return strings.TrimSpace(commit.Operation) == "delete" || commit.Record.Deleted
}

func (r RecordStore) liveRelationRow(ctx context.Context, tx TransactionExecutor, tenantID, object, field, id string) (bool, error) {
	b := query.NewTenantSelectBuilder(r.store.SQLRenderer, object, tenantID).Columns(recordBusinessIDColumn(object)).
		Where(query.And(query.Equal("deleted", false), query.Equal(field, id))).Limit(1)
	if r.store.RuntimeEngine.Capabilities().RowLock {
		b.ForUpdate()
	}
	statement, args, err := b.Build()
	if err != nil {
		return false, err
	}
	var found string
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
