package record

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// ListDueRecordTimerTenants returns the tenant partitions with timer
// work due for claiming. Record Timer owns the scheduling semantics; this
// persistence adapter only performs the partition query.
func (r RecordStore) ListDueRecordTimerTenants(ctx context.Context, object definitionmodel.ObjectSchema, now time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(object.Key) == "" {
		return nil, fmt.Errorf("record tenant object key is required")
	}
	s := r.store
	nowValue := now.UTC().UnixMilli()
	predicate := query.Or(
		query.And(query.Equal("status", "scheduled"), query.LessThanOrEqual("due_at", nowValue)),
		query.And(query.Equal("status", "leased"), query.LessThanOrEqual("due_at", nowValue), query.LessThanOrEqual("lease_expires_at", nowValue)),
	)
	queryValue, args, buildErr := query.NewSelectBuilder(s.SQLRenderer, object.Key).Columns("tenant_id").Distinct().Where(predicate).OrderBy(query.Ascending("tenant_id")).Build()
	if buildErr != nil {
		return nil, buildErr
	}
	rows, err := r.database().QueryContext(ctx, queryValue, args...)
	if err != nil {
		return nil, fmt.Errorf("list record tenants: %w", err)
	}
	defer rows.Close()
	tenants := []string{}
	for rows.Next() {
		var tenantID string
		if err := rows.Scan(&tenantID); err != nil {
			return nil, err
		}
		if tenantID = strings.TrimSpace(tenantID); tenantID != "" {
			tenants = append(tenants, tenantID)
		}
	}
	return tenants, rows.Err()
}
