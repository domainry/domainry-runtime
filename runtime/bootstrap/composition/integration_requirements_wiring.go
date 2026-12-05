package composition

import (
	"context"
	"fmt"

	integrationsdk "github.com/domainry/domainry-integration-sdk"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func IntegrationConnectionRequirements(values []integrationsdk.ConnectionRequirement) []integrationsdk.ConnectionRequirement {
	result := make([]integrationsdk.ConnectionRequirement, len(values))
	for index, value := range values {
		value.TenantID = principalmodel.InstallationTenantID
		value.Config = append([]byte(nil), value.Config...)
		result[index] = value
	}
	return result
}

// SynchronizeTenantIntegrationEventMappings publishes a complete snapshot
// for one tenant. The frozen project definitions contain no tenant scope.
func SynchronizeTenantIntegrationEventMappings(ctx context.Context, owner integrationsdk.Requirements, mappings []integrationsdk.EventMappingRequirement, tenantID string) error {
	if len(mappings) == 0 {
		return nil
	}
	tenant, err := principalmodel.NewTenantID(tenantID)
	if err != nil {
		return fmt.Errorf("publish Integration event mappings: %w", err)
	}
	scoped := make([]integrationsdk.EventMappingRequirement, len(mappings))
	for index, mapping := range mappings {
		mapping.TenantID = tenant.String()
		scoped[index] = mapping
	}
	if err := owner.SynchronizeEventMappings(ctx, scoped); err != nil {
		return fmt.Errorf("publish Integration event mappings for Tenant %q: %w", tenant, err)
	}
	return nil
}
