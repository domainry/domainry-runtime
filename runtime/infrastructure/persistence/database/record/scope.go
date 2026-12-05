package record

import (
	"fmt"

	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func requireRecordTenantID(value string) (string, error) {
	tenantID, err := principalmodel.NewTenantID(value)
	if err != nil {
		return "", fmt.Errorf("record tenant: %w", err)
	}
	return tenantID.String(), nil
}
