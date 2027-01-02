package lifecyclemodule

import (
	"context"
	"fmt"
	"slices"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-orm/query"
)

func (e OwnerExecutor) archiveChildCollections(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, parentID string, children []relationalChildCollection, purge bool) (int64, int64, error) {
	var archived, purged int64
	for _, child := range children {
		queryValue, args, buildErr := query.NewTenantSelectBuilder(e.renderer, child.table, job.TenantID).Columns(child.idColumn).Where(query.Equal(child.parentColumn, parentID)).OrderBy(query.Ascending(child.idColumn)).Build()
		if buildErr != nil {
			return archived, purged, buildErr
		}
		rows, err := e.database(ctx).QueryContext(ctx, queryValue, args...)
		if err != nil {
			return archived, purged, err
		}
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return archived, purged, err
			}
			ids = append(ids, id)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return archived, purged, err
		}
		_ = rows.Close()
		for _, id := range ids {
			match := query.And(query.Equal(child.idColumn, id), query.Equal(child.parentColumn, parentID))
			created, err := e.archiveCandidate(ctx, job, policy, cleanupSpec{table: child.table, idColumn: child.idColumn, tenantColumn: child.tenantColumn}, id, match)
			if err != nil {
				return archived, purged, err
			}
			if created {
				archived++
			}
		}
		if !purge {
			continue
		}
		// Only delete the children whose archives we verified. Keep the number
		// of bind parameters bounded even for long event histories.
		for batch := range slices.Chunk(ids, 256) {
			keys := make([]any, len(batch))
			for i, id := range batch {
				keys[i] = id
			}
			match := query.And(query.Equal(child.parentColumn, parentID), query.In(child.idColumn, keys...))
			queryValue, args, buildErr = query.NewTenantDeleteBuilder(e.renderer, child.table, job.TenantID).Where(match).Build()
			if buildErr != nil {
				return archived, purged, buildErr
			}
			result, err := e.database(ctx).ExecContext(ctx, queryValue, args...)
			if err != nil {
				return archived, purged, fmt.Errorf("purge child collection %s: %w", child.table, err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return archived, purged, err
			}
			if count != int64(len(batch)) {
				return archived, purged, fmt.Errorf("purge child collection %s: %w", child.table, errCleanupCandidateChanged)
			}
			purged += count
		}
	}
	return archived, purged, nil
}
