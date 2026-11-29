package deployment

import (
	"context"
	"time"

	lifecycleaccess "github.com/domainry/domainry-lifecycle-sdk/access"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func (s *DeploymentRuntimeStatusApplicationService) MonitoringSchedulerStatus(ctx context.Context) (map[string]any, error) {
	return s.scheduler.Status(ctx, principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "collect scheduler monitoring status"))
}

func (s *DeploymentRuntimeStatusApplicationService) MonitoringLifecycleStatus(ctx context.Context) (map[string]any, error) {
	if s.lifecycleHealth == nil {
		return map[string]any{}, nil
	}
	return s.lifecycleHealth.Health(ctx, lifecycleaccess.NewSystemScope(lifecycleaccess.SystemScopeGlobal, "collect lifecycle monitoring status"), time.Now().UTC())
}
