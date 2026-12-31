package database

import (
	"context"
	"fmt"
	"time"

	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	"github.com/domainry/domainry-lifecycle-sdk/modulehost"
)

// RecordRetention is an embedded owner port. Only Lifecycle reads policies
// and holds. Runtime supplies the trusted target, actor and persisted anchor.
type RecordRetention interface {
	CheckRecordDestruction(context.Context, lifecyclemodel.ResourceTarget, string, string, string, time.Time) (bool, error)
}

func (s *RuntimeStore) BindRecordRetention(port RecordRetention) error {
	if s == nil || port == nil || s.recordRetention != nil {
		return fmt.Errorf("record retention binding missing or already configured")
	}
	s.recordRetention = port
	return nil
}

func (s *RuntimeStore) CheckRecordRetention(ctx context.Context, tx modulehost.DBTX, target lifecyclemodel.ResourceTarget, key, intent, actor string, anchor time.Time) (bool, error) {
	if s.recordRetention == nil || tx == nil {
		return false, fmt.Errorf("record retention requires Lifecycle and a transaction")
	}
	return s.recordRetention.CheckRecordDestruction(modulehost.WithExecutor(ctx, tx), target, key, intent, actor, anchor)
}
