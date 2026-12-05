package runtimehost

import (
	"context"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/runtime/bootstrap"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/tenantprovision"
)

type runtimeIdentityTenantResolver struct{ database *bootstrap.ProjectDatabase }

func (resolver runtimeIdentityTenantResolver) ResolveTenant(ctx context.Context, reference identitysdk.TenantID) (identitysdk.TenantID, error) {
	id, err := tenantprovision.ResolveActiveIdentityTenant(ctx, resolver.database, string(reference))
	return identitysdk.TenantID(id), err
}
