package deployment

import "context"

// Health is the Runtime-owned operational health projection. Monitoring may
// observe the same owner facts, but Runtime liveness/readiness must not depend
// on an optional Monitoring product binding.
func (service *DeploymentRuntimeStatusApplicationService) Health(ctx context.Context) map[string]any {
	status := "ok"
	checks := map[string]string{"storage": "ok", "migration": "ok", "scheduler": "ok", "lifecycle": "ok"}
	storage, storageErr := service.MonitoringStorageStatus(ctx)
	if storageErr != nil {
		status, checks["storage"] = "degraded", "error"
	}
	migration, migrationErr := service.MonitoringMigrationStatus(ctx)
	if migrationErr != nil {
		status, checks["migration"] = "degraded", "error"
	} else if !migration.Current {
		status, checks["migration"] = "degraded", "outdated"
	}
	scheduler, schedulerErr := service.MonitoringSchedulerStatus(ctx)
	if schedulerErr != nil {
		status, checks["scheduler"] = "degraded", "error"
	}
	lifecycle, lifecycleErr := service.MonitoringLifecycleStatus(ctx)
	if lifecycleErr != nil {
		status, checks["lifecycle"] = "degraded", "error"
	}
	return map[string]any{
		"status": status, "checks": checks,
		"storage": storage, "migration": migration, "scheduler": scheduler, "lifecycle": lifecycle,
	}
}
