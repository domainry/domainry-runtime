package repository

import (
	"context"

	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

type TenantProvisionRepository interface {
	Provision(context.Context, tenantprovisionmodel.Request) (tenantprovisionmodel.Result, error)
}
