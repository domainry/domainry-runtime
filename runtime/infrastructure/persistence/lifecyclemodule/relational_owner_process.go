package lifecyclemodule

import (
	"context"
	"errors"
	"fmt"
	"time"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
	"github.com/domainry/domainry-orm/query"
)

func (e OwnerExecutor) processSpec(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, spec cleanupSpec, holds []lifecyclemodel.LegalHold, cutoff time.Time, limit int, position cleanupPosition) (lifecyclemodel.CleanupBatchResult, error) {
	needsTransaction := spec.purgeGuard != nil || len(spec.childCollections) > 0
	if !needsTransaction || job.Operation != lifecyclemodel.OperationPurge || job.DryRun || modulehost.ExecutorFromContext(ctx, nil) != nil {
		return e.processCandidates(ctx, job, policy, spec, holds, cutoff, limit, position)
	}
	tx, err := e.db.BeginTx(ctx, nil)
	if err != nil {
		return lifecyclemodel.CleanupBatchResult{}, err
	}
	defer tx.Rollback()
	result, err := e.processCandidates(modulehost.WithExecutor(ctx, tx), job, policy, spec, holds, cutoff, limit, position)
	if err != nil {
		return lifecyclemodel.CleanupBatchResult{}, err
	}
	if err = tx.Commit(); err != nil {
		return lifecyclemodel.CleanupBatchResult{}, err
	}
	return result, nil
}

type cleanupPage struct {
	items []cleanupPosition
	more  bool
}

// Release the cursor before querying the archive store, including on single-connection stores.
func (e OwnerExecutor) readCandidates(ctx context.Context, tenantID string, spec cleanupSpec, cutoff time.Time, limit int, position cleanupPosition) (cleanupPage, error) {
	const candidateAlias = "candidate"
	predicate := cleanupPredicate(spec, cutoff, candidateAlias)
	if position.id != nil {
		predicate = query.And(predicate, query.Or(
			query.GreaterThan(spec.timeColumn, position.timestamp),
			query.And(query.Equal(spec.timeColumn, position.timestamp), query.GreaterThan(spec.idColumn, position.id)),
		))
	}
	builder := query.NewSelectBuilder(e.renderer, spec.table).Alias(candidateAlias).Columns(spec.idColumn, spec.timeColumn)
	if spec.tenantColumn != "" {
		builder = query.NewTenantSelectBuilder(e.renderer, spec.table, tenantID).Alias(candidateAlias).Columns(spec.idColumn, spec.timeColumn)
	}
	queryValue, args, buildErr := builder.Where(predicate).OrderBy(query.Ascending(spec.timeColumn), query.Ascending(spec.idColumn)).Limit(limit + 1).Build()
	if buildErr != nil {
		return cleanupPage{}, buildErr
	}
	rows, err := e.database(ctx).QueryContext(ctx, queryValue, args...)
	if err != nil {
		return cleanupPage{}, err
	}
	defer rows.Close()
	page := cleanupPage{items: make([]cleanupPosition, 0, limit)}
	for rows.Next() {
		if len(page.items) == limit {
			page.more = true
			break
		}
		item := cleanupPosition{spec: position.spec}
		if err := rows.Scan(&item.id, &item.timestamp); err != nil {
			return cleanupPage{}, err
		}
		if bytes, ok := item.id.([]byte); ok {
			item.id = string(bytes)
		}
		switch id := item.id.(type) {
		case int64:
		case string:
			if id == "" {
				return cleanupPage{}, fmt.Errorf("empty lifecycle cleanup candidate ID")
			}
		default:
			return cleanupPage{}, fmt.Errorf("unsupported lifecycle cleanup candidate ID type %T", item.id)
		}
		page.items = append(page.items, item)
	}
	if err := rows.Err(); err != nil {
		return cleanupPage{}, err
	}
	if err := rows.Close(); err != nil {
		return cleanupPage{}, err
	}
	return page, nil
}

func (p cleanupPosition) match(spec cleanupSpec, cutoff time.Time) query.Predicate {
	return query.And(query.Equal(spec.idColumn, p.id), query.Equal(spec.timeColumn, p.timestamp), cleanupPredicate(spec, cutoff, spec.table))
}

func (e OwnerExecutor) processCandidates(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, spec cleanupSpec, holds []lifecyclemodel.LegalHold, cutoff time.Time, limit int, position cleanupPosition) (lifecyclemodel.CleanupBatchResult, error) {
	page, err := e.readCandidates(ctx, job.TenantID, spec, cutoff, limit, position)
	if err != nil {
		return lifecyclemodel.CleanupBatchResult{}, err
	}
	result := lifecyclemodel.CleanupBatchResult{Done: !page.more}
	for _, candidate := range page.items {
		id := fmt.Sprint(candidate.id)
		result.Checkpoint = candidate.checkpoint()
		result.Scanned++
		eligibleAt := lifecycleCandidateTime(candidate.timestamp, spec.unixNanoTime)
		if result.OldestEligible.IsZero() || eligibleAt.Before(result.OldestEligible) {
			result.OldestEligible = eligibleAt
		}
		if lifecycleHeld(holds, e.owner, spec.table, id, job.UpdatedAt) {
			result.Skipped++
			continue
		}
		if job.Operation == lifecyclemodel.OperationPurge {
			referenced, referenceErr := e.cleanupCandidateReferenced(ctx, job.TenantID, id, spec.referenceChecks)
			if referenceErr != nil {
				return result, referenceErr
			}
			if referenced {
				result.Skipped++
				continue
			}
		}
		if job.DryRun {
			continue
		}
		if spec.purgeGuard != nil && job.Operation == lifecyclemodel.OperationPurge {
			ok, err := spec.purgeGuard(ctx, e.database(ctx), job, id, eligibleAt)
			if err != nil {
				return result, err
			}
			if !ok {
				result.Skipped++
				continue
			}
		}
		// A record may have been restored or rescheduled since the scan.
		match := candidate.match(spec, cutoff)
		archived, archiveErr := e.archiveCandidate(ctx, job, policy, spec, id, match)
		if errors.Is(archiveErr, errCleanupCandidateChanged) && spec.purgeGuard == nil {
			result.Skipped++
			continue
		}
		if archiveErr != nil {
			result.Failed++
			return result, archiveErr
		}
		if archived {
			result.Archived++
		}
		if len(spec.childCollections) > 0 {
			childArchived, childPurged, childErr := e.archiveChildCollections(ctx, job, policy, id, spec.childCollections, job.Operation == lifecyclemodel.OperationPurge)
			result.Archived, result.Purged = result.Archived+childArchived, result.Purged+childPurged
			if childErr != nil {
				result.Failed++
				return result, childErr
			}
		}
		if job.Operation == lifecyclemodel.OperationArchive {
			continue
		}
		// A newly added child must prevent the parent from disappearing.
		for _, child := range spec.childCollections {
			match = query.And(match, query.NotExists(child.table, query.And(
				query.Equal(child.tenantColumn, job.TenantID), query.Equal(child.parentColumn, id),
			)))
		}
		var deleteQuery string
		var deleteArgs []any
		var buildErr error
		if spec.tenantColumn != "" {
			deleteQuery, deleteArgs, buildErr = query.NewTenantDeleteBuilder(e.renderer, spec.table, job.TenantID).Where(match).Build()
		} else {
			deleteQuery, deleteArgs, buildErr = query.NewDeleteBuilder(e.renderer, spec.table).Where(match).Build()
		}
		if buildErr != nil {
			result.Failed++
			return result, buildErr
		}
		deleted, deleteErr := e.database(ctx).ExecContext(ctx, deleteQuery, deleteArgs...)
		if deleteErr != nil {
			result.Failed++
			return result, fmt.Errorf("purge %s %s: %w", spec.table, id, deleteErr)
		}
		count, rowsErr := deleted.RowsAffected()
		if rowsErr != nil {
			result.Failed++
			return result, fmt.Errorf("read purged %s %s count: %w", spec.table, id, rowsErr)
		}
		if count == 0 && spec.purgeGuard == nil && len(spec.childCollections) == 0 {
			result.Skipped++
			continue
		}
		if count != 1 {
			return result, fmt.Errorf("purge %s %s affected %d rows: %w", spec.table, id, count, errCleanupCandidateChanged)
		}
		result.Purged += count
	}
	return result, nil
}

func (e OwnerExecutor) cleanupCandidateReferenced(ctx context.Context, tenantID, resourceID string, checks []cleanupReferenceCheck) (bool, error) {
	for _, check := range checks {
		predicate := query.Predicate(query.Equal(check.referenceColumn, resourceID))
		builder := query.NewSelectBuilder(e.renderer, check.table).Projections(query.Project(query.CountAll()))
		if check.tenantColumn != "" {
			builder = query.NewTenantSelectBuilder(e.renderer, check.table, tenantID).Projections(query.Project(query.CountAll()))
		}
		if check.fixedColumn != "" {
			predicate = query.And(predicate, query.Equal(check.fixedColumn, check.fixedValue))
		}
		queryValue, args, buildErr := builder.Where(predicate).Build()
		if buildErr != nil {
			return false, buildErr
		}
		var count int
		if err := e.database(ctx).QueryRowContext(ctx, queryValue, args...).Scan(&count); err != nil {
			return false, err
		}
		if count > 0 {
			return true, nil
		}
	}
	return false, nil
}

func lifecycleHeld(holds []lifecyclemodel.LegalHold, owner, resourceType, resourceID string, now time.Time) bool {
	for _, hold := range holds {
		if now.Before(hold.StartsAt) || (hold.EndsAt != nil && !now.Before(*hold.EndsAt)) {
			continue
		}
		if (hold.Owner == "" || hold.Owner == owner) && (hold.ResourceType == "" || hold.ResourceType == resourceType) && (hold.ResourceID == "" || hold.ResourceID == resourceID) {
			return true
		}
	}
	return false
}
