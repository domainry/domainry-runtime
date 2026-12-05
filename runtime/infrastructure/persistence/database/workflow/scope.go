package workflow

import (
	"fmt"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func requireWorkflowTenantID(value string) (string, error) {
	tenantID, err := principalmodel.NewTenantID(value)
	if err != nil {
		return "", fmt.Errorf("workflow tenant: %w", err)
	}
	return tenantID.String(), nil
}
