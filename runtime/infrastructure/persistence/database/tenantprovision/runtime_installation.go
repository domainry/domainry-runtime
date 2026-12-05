package tenantprovision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/domainry/domainry-orm/query"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"
)

type Installation struct {
	TenantID      string
	InitializedAt string
}

func LoadInstallation(ctx context.Context, store *database.RuntimeStore) (Installation, bool, error) {
	if store == nil {
		return Installation{}, false, fmt.Errorf("Runtime installation store is required")
	}
	installationIdentity, err := store.InstallationIdentity(ctx)
	if err != nil {
		return Installation{}, false, err
	}
	statement, arguments, err := query.NewSelectBuilder(store.RuntimeRenderer(), "_tenants").
		Columns("tenant_id", "created_at").
		Where(query.Equal("initial_installation_identity", installationIdentity)).Build()
	if err != nil {
		return Installation{}, false, err
	}
	var result Installation
	var initializedAt int64
	err = store.DB().QueryRowContext(ctx, statement, arguments...).Scan(&result.TenantID, &initializedAt)
	if errors.Is(err, sql.ErrNoRows) {
		tenantStatement, tenantArguments, buildErr := query.NewSelectBuilder(store.RuntimeRenderer(), "_tenants").
			Columns("tenant_id").Build()
		if buildErr != nil {
			return Installation{}, false, buildErr
		}
		var tenantID string
		tenantErr := store.DB().QueryRowContext(ctx, tenantStatement, tenantArguments...).Scan(&tenantID)
		if tenantErr == nil {
			return Installation{}, false, fmt.Errorf("Runtime initial Tenant authority is missing for existing Tenant %q; explicit migration is required", strings.TrimSpace(tenantID))
		}
		if !errors.Is(tenantErr, sql.ErrNoRows) {
			return Installation{}, false, fmt.Errorf("inspect Runtime initial Tenant state: %w", tenantErr)
		}
		return Installation{}, false, nil
	}
	if err != nil {
		return Installation{}, false, fmt.Errorf("load Runtime initial Tenant: %w", err)
	}
	result.InitializedAt = timevalue.String(initializedAt)
	if strings.TrimSpace(result.TenantID) == "" || strings.EqualFold(strings.TrimSpace(result.TenantID), "default") {
		return Installation{}, false, fmt.Errorf("Runtime initial Tenant authority is corrupt")
	}
	return result, true, nil
}
