package repository

import (
	"context"

	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

type TenantAdministrationRepository interface {
	ListTenantCatalog(context.Context, string, int) ([]tenantprovisionmodel.CatalogEntry, bool, error)
	SetTenantStatus(context.Context, tenantprovisionmodel.AdministrationActor, string, int, string, string) (tenantprovisionmodel.LifecycleResult, error)
}
