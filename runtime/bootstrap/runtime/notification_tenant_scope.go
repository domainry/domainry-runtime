package runtime

import (
	"fmt"
	"strings"

	notificationsdk "github.com/domainry/domainry-notification-sdk"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

// notificationTenantScope binds Notification to the initialized tenant.
type notificationTenantScope struct {
	tenantID       string
	applicationKey string
}

func resolveNotificationTenantScope(cfg config.Config) (notificationTenantScope, error) {
	tenantID := strings.TrimSpace(cfg.NotificationTenantID)
	applicationKey := strings.TrimSpace(cfg.NotificationApplicationKey)
	if tenantID == "" || applicationKey == "" {
		return notificationTenantScope{}, fmt.Errorf("Notification Tenant scope is required")
	}
	return notificationTenantScope{tenantID: tenantID, applicationKey: applicationKey}, nil
}

func (scope notificationTenantScope) applicationRef() notificationsdk.ApplicationRef {
	return notificationsdk.ApplicationRef{TenantID: scope.tenantID, ApplicationKey: scope.applicationKey}
}

func (scope notificationTenantScope) publicationScope() database.NotificationSaaSPublicationScope {
	return database.NotificationSaaSPublicationScope{TenantID: scope.tenantID, ApplicationKey: scope.applicationKey}
}
