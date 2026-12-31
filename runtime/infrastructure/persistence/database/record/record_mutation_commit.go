package record

import (
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"

	"github.com/domainry/domainry-foundation/mutation"
	transactioncontract "github.com/domainry/domainry-runtime/runtime/domain/transaction/contract"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"

	"context"
	"database/sql"
	"errors"
	"fmt"

	"sort"
	"strings"

	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"

	notificationpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/notification"
)

func (r RecordStore) CommitRecordMutation(ctx context.Context, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	return r.CommitRecordMutationBatch(ctx, tenantID, []transactionmodel.RecordMutationCommit{commit})
}

func (r RecordStore) CommitRecordMutationBatch(ctx context.Context, tenantID string, commits []transactionmodel.RecordMutationCommit) error {
	tenantID, err := requireRecordTenantID(tenantID)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		return nil
	}
	tx, err := r.beginRecordMutationTx(ctx, tenantID, commits)
	if err != nil {
		first := commits[0]
		return fmt.Errorf("begin record mutation: %w", database.MutationTransactionError(err, first.Object.Key, first.Record.RecordID))
	}
	defer tx.Rollback()
	if err := r.applyRecordMutationBatchTx(ctx, tx, tenantID, commits); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		first := commits[0]
		return fmt.Errorf("commit record mutation batch: %w", database.MutationTransactionError(err, first.Object.Key, first.Record.RecordID))
	}
	if !transactioncontract.ActiveTransaction(ctx) {
		r.PublishCommittedOutboxWakeups(ctx, tenantID, commits)
		r.PublishCommittedWorkflowWakeups(tenantID, commits)
		r.PublishCommittedNotificationWakeups(ctx, tenantID, commits)
		r.PublishCommittedRecordTimerWakeups(tenantID, commits)
	}
	return nil
}

func recordMutationTxOptions() *sql.TxOptions {

	return &sql.TxOptions{Isolation: sql.LevelSerializable}
}

func (r RecordStore) applyRecordMutationTx(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit, dictionaries *transactionDictionaries) error {
	if commit.Object.LedgerPolicy != nil {
		return fmt.Errorf("ledger %s requires a dedicated posting transaction", commit.Object.Key)
	}
	s := r.store
	operation := strings.TrimSpace(commit.Operation)
	if err := recordvalidation.ValidateLocalizedMutations(commit.Object, operation, commit.LocalizedValues); err != nil {
		return err
	}
	if err := verifyGeneratedCodeWrite(commit, operation); err != nil {
		return err
	}
	if commit.AuthorizationScope != nil && (operation == "update" || operation == "restore" || operation == "delete") {
		recordID := strings.TrimSpace(commit.RecordID)
		if recordID == "" {
			recordID = strings.TrimSpace(commit.Record.RecordID)
		}
		allowed, inspectErr := recordMutationScopeAllowedTx(ctx, tx, s, tenantID, commit.Object, recordID, commit.AuthorizationScope)
		if inspectErr != nil {
			return inspectErr
		}
		if !allowed {
			return mutation.PolicyConflict("backend.record.outside_scope", commit.Object.Key, recordID, "authorization_scope")
		}
	}
	if err := r.checkDeletion(ctx, tx, tenantID, commit); err != nil {
		return err
	}
	if err := dictionaries.checkWrite(ctx, tx, tenantID, commit, operation); err != nil {
		return err
	}
	if operation == "create" || operation == "update" || operation == "restore" {
		if err := r.validateRelatedAggregateInvariantsTx(ctx, tx, tenantID, commit, operation); err != nil {
			return err
		}
		if err := r.validateTemporalExclusionTx(ctx, tx, tenantID, commit, operation); err != nil {
			return err
		}
	}
	switch operation {
	case "create":
		columns := []string{recordBusinessIDColumn(commit.Object.Key), "created_at", "updated_at"}
		values := []any{commit.Record.RecordID, recordTimestampDBValue(s.RuntimeEngine, commit.Record.CreatedAt), recordTimestampDBValue(s.RuntimeEngine, commit.Record.UpdatedAt)}
		columns, values, metadataErr := appendRecordInsertMetadata(columns, values, commit.Record)
		if metadataErr != nil {
			return metadataErr
		}
		for _, field := range commit.Object.Fields {
			if recordFieldIsSystemOwned(commit.Object.Key, field.Key) {
				continue
			}
			if value, ok := commit.Record.Data[field.Key]; ok {
				columns = append(columns, field.Key)
				values = append(values, dbFieldValue(s.RuntimeEngine, field, value))
			}
		}
		builder, buildErr := s.SubjectEvidenceInsertBuilder(tenantID, commit.Object.Key, columns, values, s.SubjectResourceWriteAllowed(tenantID, commit.Object.Key, commit.Record.RecordID), s.SubjectActorWriteAllowed(tenantID, commit.AuditActorID()))
		if buildErr != nil {
			return buildErr
		}
		queryValue, args, buildErr := builder.Build()
		if buildErr != nil {
			return buildErr
		}
		result, err := tx.ExecContext(ctx, queryValue, args...)
		if err != nil {
			return fmt.Errorf("insert record mutation: %w", database.MutationConstraintError(err, commit.Object.Key, commit.Record.RecordID, mutation.MutationConflictUnique))
		}
		if affected, err := result.RowsAffected(); err != nil {
			return err
		} else if affected != 1 {
			return fmt.Errorf("runtime.subject_erased")
		}
	case "update", "restore":
		builder := query.NewTenantUpdateBuilder(s.SQLRenderer, commit.Object.Key, tenantID).Set("updated_at", recordTimestampDBValue(s.RuntimeEngine, commit.Record.UpdatedAt))
		if metadataErr := applyRecordUpdateBuilder(builder, commit.Record, operation == "restore" || commit.Record.Deleted); metadataErr != nil {
			return metadataErr
		}
		predicates := []query.Predicate{query.Equal(recordBusinessIDColumn(commit.Object.Key), commit.Record.RecordID), s.SubjectRecordWriteAllowed(tenantID, commit.Object.Key, commit.Record.RecordID, commit.AuditActorID())}
		for _, field := range commit.Object.Fields {
			if recordFieldIsSystemOwned(commit.Object.Key, field.Key) {
				continue
			}
			if value, ok := commit.Record.Data[field.Key]; ok {
				if field.GeneratedCode.Enabled() {
					predicates = append(predicates, query.Equal(field.Key, value))
					continue
				}
				builder.Set(field.Key, dbFieldValue(s.RuntimeEngine, field, value))
			}
		}
		if commit.AuthorizationScope != nil {
			authorizationPredicate, err := querypersistence.BuildTenantPredicate(s, tenantID, recordmodel.RecordListQuery{
				AuthorizationMode: recordmodel.RecordQueryAuthorizationPredicate, RootObjectKey: commit.Object.Key, ScopeExpression: commit.AuthorizationScope,
			})
			if err != nil {
				return fmt.Errorf("compile record mutation authorization scope: %w", err)
			}
			predicates = append(predicates, authorizationPredicate)
		}
		conditionKeys := make([]string, 0, len(commit.Conditions))
		for key := range commit.Conditions {
			if strings.TrimSpace(key) != "" && key != "id" && key != "updated_at" {
				conditionKeys = append(conditionKeys, key)
			}
		}
		sort.Strings(conditionKeys)
		for _, key := range conditionKeys {
			predicates = append(predicates, query.Equal(key, recordConditionDBValue(s.RuntimeEngine, commit.Object, key, commit.Conditions[key])))
		}
		for _, mutationPredicate := range commit.Predicates {
			predicate, err := recordMutationPredicate(commit.Object, mutationPredicate, s.RuntimeEngine)
			if err != nil {
				return err
			}
			predicates = append(predicates, predicate)
		}
		predicates = appendOptimisticPredicates(s, predicates, commit)
		queryValue, args, buildErr := builder.Where(query.And(predicates...)).Build()
		if buildErr != nil {
			return buildErr
		}
		result, err := tx.ExecContext(ctx, queryValue, args...)
		if err != nil {
			return fmt.Errorf("update record mutation: %w", database.MutationConstraintError(err, commit.Object.Key, commit.Record.RecordID, mutation.MutationConflictUnique))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect record mutation update: %w", err)
		}
		if affected == 0 {
			if expected := strings.TrimSpace(commit.OptimisticUpdatedAt()); expected != "" {
				var current any
				lookup, lookupArgs, buildErr := query.NewTenantSelectBuilder(s.SQLRenderer, commit.Object.Key, tenantID).Columns("updated_at").Where(query.Equal(recordBusinessIDColumn(commit.Object.Key), commit.Record.RecordID)).Limit(1).Build()
				if buildErr != nil {
					return buildErr
				}
				err := tx.QueryRowContext(ctx, lookup, lookupArgs...).Scan(&current)
				if errors.Is(err, sql.ErrNoRows) || (err == nil && strings.TrimSpace(recordTimestampValue(current)) != expected) {
					return mutation.MutationConflict(commit.Object.Key, commit.Record.RecordID, mutation.MutationConflictOptimistic, nil)
				}
				if err != nil {
					return fmt.Errorf("inspect record mutation optimistic conflict: %w", err)
				}
			}
			if len(commit.Predicates) > 0 {
				predicate := commit.Predicates[0]
				return mutation.PolicyConflict(predicate.ErrorCode, commit.Object.Key, commit.Record.RecordID, predicate.Field)
			}
			return mutation.MutationConflict(commit.Object.Key, commit.Record.RecordID, mutation.MutationConflictOptimistic, nil)
		}
	case "conditional_update_many":
		if rule, blocked := recordvalidation.RecordSetMutationBlocker(commit.Object); blocked {
			return mutation.PolicyConflict(recordvalidation.SetMutationUnsupportedCode, commit.Object.Key, commit.Record.RecordID, rule.Key)
		}
		if err := r.applyConditionalUpdateManyTx(ctx, tx, tenantID, commit); err != nil {
			return err
		}
	case "delete":
		id := strings.TrimSpace(commit.RecordID)
		if id == "" {
			id = commit.Record.RecordID
		}
		predicates := []query.Predicate{query.Equal(recordBusinessIDColumn(commit.Object.Key), id), s.SubjectRecordWriteAllowed(tenantID, commit.Object.Key, id, commit.AuditActorID())}
		if commit.AuthorizationScope != nil {
			authorizationPredicate, err := querypersistence.BuildTenantPredicate(s, tenantID, recordmodel.RecordListQuery{
				AuthorizationMode: recordmodel.RecordQueryAuthorizationPredicate, RootObjectKey: commit.Object.Key, ScopeExpression: commit.AuthorizationScope,
			})
			if err != nil {
				return fmt.Errorf("compile record delete authorization scope: %w", err)
			}
			predicates = append(predicates, authorizationPredicate)
		}
		predicates = appendOptimisticPredicates(s, predicates, commit)
		queryValue, args, buildErr := query.NewTenantDeleteBuilder(s.SQLRenderer, commit.Object.Key, tenantID).Where(query.And(predicates...)).Build()
		if buildErr != nil {
			return buildErr
		}
		result, err := tx.ExecContext(ctx, queryValue, args...)
		if err != nil {
			return fmt.Errorf("delete record mutation: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect record mutation delete: %w", err)
		}
		if affected == 0 {
			return mutation.MutationConflict(commit.Object.Key, id, mutation.MutationConflictOptimistic, nil)
		}
		if len(recordmodel.RecordLocalizedFieldKeys(commit.Object)) > 0 {
			if err := r.deleteRecordLocalizedValuesTx(ctx, tx, tenantID, commit.Object.Key, id); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("unsupported record mutation operation %q", commit.Operation)
	}
	if operation != "delete" {
		if err := r.applyRecordLocalizedMutationsTx(ctx, tx, tenantID, commit.Object, commit.Record.RecordID, commit.Record.UpdatedAt, commit.LocalizedValues); err != nil {
			return err
		}
	}
	if commit.Audit != nil {
		audit := *commit.Audit
		audit.TenantID = tenantID
		if err := r.insertAuditEventTx(ctx, tx, audit); err != nil {
			return err
		}
	}
	for _, audit := range commit.Audits {
		audit.TenantID = tenantID
		if err := r.insertAuditEventTx(ctx, tx, audit); err != nil {
			return err
		}
	}
	for _, message := range commit.Outbox {
		message.TenantID = tenantID
		if err := r.insertPublicationHandoffTx(ctx, tx, message); err != nil {
			return err
		}
	}
	for _, intent := range commit.WorkflowIntents {
		intent.TenantID = tenantID
		if err := r.insertWorkflowIntentTx(ctx, tx, intent); err != nil {
			return err
		}
	}
	for _, start := range commit.WorkflowStarts {
		if err := r.insertWorkflowStartTx(ctx, tx, tenantID, start); err != nil {
			return err
		}
	}
	for _, withdrawal := range commit.WorkflowWithdrawals {
		if err := database.ApplyWorkflowWithdrawalTx(ctx, r.store, tx, tenantID, withdrawal); err != nil {
			return err
		}
	}
	for _, event := range commit.NotificationEvents {
		event.TenantID = tenantID
		if err := notificationpersistence.NewInboxEventWriter(r.store).InsertEventTx(ctx, tx, event); err != nil {
			return err
		}
	}
	return r.registerRecordTimerWakeup(ctx, tenantID, commit)
}

func (r RecordStore) applyConditionalUpdateManyTx(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	if commit.SetExpectedAffected < 1 || commit.SetExpectedAffected > 200 || len(commit.SetRecordIDs) != commit.SetExpectedAffected || len(commit.Record.Data) == 0 || commit.SetFilterExpression == nil || len(commit.SetExactCoverageValues) != commit.SetExpectedAffected {
		return fmt.Errorf("conditional update-many commit is invalid")
	}
	ids := make([]any, 0, len(commit.SetRecordIDs))
	seen := map[string]bool{}
	for _, raw := range commit.SetRecordIDs {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			return fmt.Errorf("conditional update-many record set is invalid")
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if err := r.store.GuardSubjectRecordsWrite(ctx, tx, tenantID, commit.Object.Key, commit.SetRecordIDs, commit.Record.UpdateBy); err != nil {
		return err
	}
	filter, err := recordvalidation.RecordNormalizeFilterExpression(commit.Object, commit.SetFilterExpression)
	if err != nil {
		return fmt.Errorf("normalize conditional update-many filter: %w", err)
	}
	authorizationMode := recordmodel.RecordQueryAuthorizationUnrestricted
	if commit.AuthorizationScope != nil {
		authorizationMode = recordmodel.RecordQueryAuthorizationPredicate
	}
	queryValue := recordQueryDBValues(r.store.RuntimeEngine, commit.Object, recordmodel.RecordListQuery{
		AuthorizationMode: authorizationMode,
		RootObjectKey:     commit.Object.Key, ScopeExpression: commit.AuthorizationScope,
		FilterExpression: filter, OwnerOrganizationScopeID: strings.TrimSpace(commit.SetOwnerOrganizationScope),
	})
	predicate, err := recordLocalizedSearchPredicate(r.store, tenantID, commit.Object, queryValue)
	if err != nil {
		return fmt.Errorf("compile conditional update-many scope: %w", err)
	}
	predicate = query.And(predicate, query.In(recordBusinessIDColumn(commit.Object.Key), ids...))
	builder := query.NewTenantUpdateBuilder(r.store.SQLRenderer, commit.Object.Key, tenantID).
		Set("updated_at", recordTimestampDBValue(r.store.RuntimeEngine, commit.Record.UpdatedAt))
	if userID := strings.TrimSpace(commit.Record.UpdateBy); userID != "" {
		builder.Set("update_by", userID)
	}
	fields := make([]string, 0, len(commit.Record.Data))
	fieldCatalog := map[string]definitionmodel.FieldSchema{"id": {Key: "id", Type: "text"}}
	for _, field := range commit.Object.Fields {
		fieldCatalog[field.Key] = field
	}
	coverageFieldKey, coverageValues, err := r.conditionalUpdateManyCoverageDBValues(commit)
	if err != nil {
		return err
	}
	for key := range commit.Record.Data {
		if _, ok := fieldCatalog[key]; !ok || recordFieldIsSystemOwned(commit.Object.Key, key) {
			return fmt.Errorf("conditional update-many field %q is invalid", key)
		}
		fields = append(fields, key)
	}
	sort.Strings(fields)
	for _, key := range fields {
		builder.Set(key, dbFieldValue(r.store.RuntimeEngine, fieldCatalog[key], commit.Record.Data[key]))
	}
	predicate = query.And(predicate, query.In(coverageFieldKey, coverageValues...))
	statement, args, err := builder.Where(predicate).Build()
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, statement, args...)
	if err != nil {
		return fmt.Errorf("conditional update-many mutation: %w", database.MutationConstraintError(err, commit.Object.Key, commit.Record.RecordID, mutation.MutationConflictUnique))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("inspect conditional update-many mutation: %w", err)
	}
	if affected != int64(commit.SetExpectedAffected) {
		return mutation.PolicyConflict("backend.action.conditional_update_many_affected_mismatch", commit.Object.Key, commit.Record.RecordID, "affected_count")
	}
	return nil
}

func appendOptimisticPredicates(s *database.RuntimeStore, predicates []query.Predicate, commit transactionmodel.RecordMutationCommit) []query.Predicate {
	if expected := commit.Optimistic.ExpectedVersion; expected != nil {
		predicates = append(predicates, query.Equal("version", *expected))
	}
	if expected := strings.TrimSpace(commit.OptimisticUpdatedAt()); expected != "" {
		predicates = append(predicates, query.Equal("updated_at", recordTimestampDBValue(s.RuntimeEngine, expected)))
	}
	return predicates
}
