package automation

import (
	"fmt"
	"strings"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

func automationTenantID(value string) (string, error) {
	tenant, err := principalmodel.NewTenantID(value)
	if err != nil {
		return "", err
	}
	return tenant.String(), nil
}

func automationExecutionTenantID(tenantID, embeddedTenantID string) (string, error) {
	tenantID, err := automationTenantID(tenantID)
	if err != nil {
		return "", err
	}
	if embeddedTenantID = strings.TrimSpace(embeddedTenantID); embeddedTenantID != "" && embeddedTenantID != tenantID {
		return "", fmt.Errorf("automation execution tenant does not match repository tenant")
	}
	return tenantID, nil
}

func stringsJoinIdentifiers(store *database.RuntimeStore, columns ...string) string {
	values := make([]string, 0, len(columns))
	for _, column := range columns {
		values = append(values, store.Identifier(column))
	}
	return strings.Join(values, ", ")
}

func stringsJoinPlaceholders(store *database.RuntimeStore, count int) string {
	values := make([]string, 0, count)
	for position := 1; position <= count; position++ {
		values = append(values, store.Placeholder(position))
	}
	return strings.Join(values, ", ")
}

func nonNilMap(value map[string]any) map[string]any {
	if value == nil {
		return map[string]any{}
	}
	return value
}
