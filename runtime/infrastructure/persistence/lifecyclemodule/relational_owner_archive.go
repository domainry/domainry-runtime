package lifecyclemodule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-orm/query"
)

var errCleanupCandidateChanged = errors.New("cleanup candidate changed")

func (e OwnerExecutor) archiveCandidate(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, spec cleanupSpec, resourceID string, predicate query.Predicate) (bool, error) {
	if e.archives == nil {
		return false, fmt.Errorf("Lifecycle archive store is unavailable")
	}
	exists, err := e.archives.Archived(ctx, job.TenantID, spec.table, resourceID, policy.Policy.Key)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil
	}
	builder := query.NewSelectBuilder(e.renderer, spec.table).Projections(query.Project(query.Star()))
	if spec.tenantColumn != "" {
		builder = query.NewTenantSelectBuilder(e.renderer, spec.table, job.TenantID).Projections(query.Project(query.Star()))
	}
	queryValue, args, buildErr := builder.Where(predicate).Build()
	if buildErr != nil {
		return false, buildErr
	}
	rows, err := e.database(ctx).QueryContext(ctx, queryValue, args...)
	if err != nil {
		return false, err
	}
	columns, err := rows.Columns()
	if err != nil {
		return false, errors.Join(err, rows.Close())
	}
	if !rows.Next() {
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return false, err
		}
		return false, errCleanupCandidateChanged
	}
	values, pointers := make([]any, len(columns)), make([]any, len(columns))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := rows.Scan(pointers...); err != nil {
		return false, errors.Join(err, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	payload := map[string]any{}
	for index, column := range columns {
		if bytes, ok := values[index].([]byte); ok {
			payload[column] = string(bytes)
		} else {
			payload[column] = values[index]
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	return e.archivePayload(ctx, job, policy, spec.table, resourceID, raw)
}

func (e OwnerExecutor) archivePayload(ctx context.Context, job lifecyclemodel.CleanupJob, policy lifecyclemodel.PolicyVersion, sourceTable, resourceID string, raw []byte) (bool, error) {
	if e.archives == nil {
		return false, fmt.Errorf("Lifecycle archive store is unavailable")
	}
	return e.archives.ArchivePayload(ctx, e.owner, job, policy, sourceTable, resourceID, raw)
}
