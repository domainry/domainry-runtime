package lifecyclemodule

import (
	"context"
	"fmt"
	"time"
)

func (e OwnerExecutor) previewSpec(ctx context.Context, tenantID string, spec cleanupSpec, policyKey string, cutoff time.Time) (int64, time.Time, error) {
	if e.archives == nil {
		return 0, time.Time{}, fmt.Errorf("Lifecycle archive store is unavailable")
	}
	const pageSize = 128
	var position cleanupPosition
	var count int64
	var oldest time.Time
	for {
		page, err := e.readCandidates(ctx, tenantID, spec, cutoff, pageSize, position)
		if err != nil {
			return 0, time.Time{}, err
		}
		for _, item := range page.items {
			archived, err := e.archives.Archived(ctx, tenantID, spec.table, fmt.Sprint(item.id), policyKey)
			if err != nil {
				return 0, time.Time{}, err
			}
			if archived {
				continue
			}
			count++
			value := lifecycleCandidateTime(item.timestamp, spec.unixNanoTime)
			if !value.IsZero() && (oldest.IsZero() || value.Before(oldest)) {
				oldest = value
			}
		}
		if !page.more {
			return count, oldest, nil
		}
		position = page.items[len(page.items)-1]
	}
}

func lifecycleCandidateTime(value any, unixNano bool) time.Time {
	if unixNano {
		if timestamp, ok := value.(int64); ok {
			return time.Unix(0, timestamp).UTC()
		}
		return time.Time{}
	}
	switch timestamp := value.(type) {
	case int64:
		return time.UnixMilli(timestamp).UTC()
	default:
		return time.Time{}
	}
}
