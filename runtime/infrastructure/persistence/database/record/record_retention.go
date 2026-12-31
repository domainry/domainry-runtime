package record

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/mutation"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

const retentionConflict = "backend.policy.retention_guard"

func (r RecordStore) checkDeletion(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	object := commit.Object
	if !object.HasRecordRetention() {
		return nil
	}
	id := commit.Record.RecordID
	intent := "soft_delete"
	switch {
	case strings.TrimSpace(commit.Operation) == "delete":
		intent = "hard_delete"
		if commit.RecordID != "" {
			id = commit.RecordID
		}
		if object.LifecyclePolicy.Mode == definitionmodel.ObjectLifecycleSoftDeleteOnly {
			return mutation.PolicyConflict(retentionConflict, object.Key, "", "")
		}
	case commit.Record.Deleted:
		if commit.Operation != "update" || object.LifecyclePolicy.Mode != definitionmodel.ObjectLifecycleSoftDeleteOnly || commit.Record.Data["status"] != "deleted" {
			return mutation.PolicyConflict(retentionConflict, object.Key, "", "")
		}
	case commit.Record.Data["status"] == "deleted":
		return mutation.PolicyConflict(retentionConflict, object.Key, "", "")
	default:
		return nil
	}
	return r.requireDestruction(ctx, tx, tenantID, object, id, intent, commit.AuditActorID())
}

// A candidate record may have been supplied by a previous plan. The start of
// retention is always the immutable timestamp read inside this transaction.
func (r RecordStore) requireDestruction(ctx context.Context, tx TransactionExecutor, tenantID string, object definitionmodel.ObjectSchema, id, intent, actor string) error {
	if !object.HasRecordRetention() {
		return nil
	}
	statement, args, err := query.NewTenantSelectBuilder(r.store.SQLRenderer, object.Key, tenantID).Columns("created_at").
		Where(query.Equal(recordBusinessIDColumn(object.Key), id)).Limit(1).Build()
	if err != nil {
		return err
	}
	var raw any
	if err := tx.QueryRowContext(ctx, statement, args...).Scan(&raw); err != nil {
		return fmt.Errorf("read record retention anchor: %w", err)
	}
	millis := timevalue.Millis(raw)
	if millis <= 0 || actor == "" {
		return fmt.Errorf("record retention requires a trusted creation time and actor")
	}
	target := lifecyclemodel.ResourceTarget{TenantID: tenantID, Owner: "record", ResourceType: object.Key, ResourceID: id}
	ok, err := r.store.CheckRecordRetention(ctx, tx, target, object.LifecyclePolicy.Retention.PolicyKey, intent, actor, time.UnixMilli(millis).UTC())
	if err != nil {
		return fmt.Errorf("evaluate record retention: %w", err)
	}
	if !ok {
		return mutation.PolicyConflict(retentionConflict, object.Key, "", "")
	}
	return nil
}
