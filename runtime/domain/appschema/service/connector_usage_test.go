package service

import (
	"testing"

	identity "github.com/domainry/domainry-identity-sdk"
	schema "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	principal "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	fixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func TestProjectUsageRestrictedToCatalogAdministrators(t *testing.T) {
	base := schema.ApplicationSchemaSnapshot{Integrations: schema.IntegrationSchema{ProjectUsage: &schema.ProjectConnectorUsage{Connections: []schema.ConnectionUse{{Key: "checkout"}}}}}
	base.Integrations.BindingIssues = []schema.ConnectorBindingIssue{{Connection: "checkout"}}
	clone := CloneIntegrationSchema(base.Integrations)
	clone.ProjectUsage.Connections[0].Key = "other"
	clone.BindingIssues[0].Connection = "other"
	if base.Integrations.BindingIssues[0].Connection != "checkout" || base.Integrations.ProjectUsage.Connections[0].Key != "checkout" {
		t.Fatal("shared mutable usage")
	}
	authorized := func(permission string, scope identity.DataScope) principal.Principal {
		p := []string{permission}
		return fixture.Attach(principal.Principal{Principal: identity.Principal{Known: true, TenantID: "tenant-a"}}, fixture.Bundle{Permissions: p, DataPolicies: fixture.DataPoliciesForPermissions(p, scope)})
	}
	admin := SnapshotForPrincipal(base, authorized("integration.connectors.list", identity.DataScopeAll))
	if len(admin.Integrations.BindingIssues) != 1 || admin.Integrations.ProjectUsage == nil {
		t.Fatal("missing administrator usage")
	}
	for _, user := range []principal.Principal{{}, authorized("integration.connectors.list", identity.DataScopeOwner), authorized("order.read", identity.DataScopeAll)} {
		result := SnapshotForPrincipal(base, user)
		if len(result.Integrations.BindingIssues) != 0 || result.Integrations.ProjectUsage != nil || result.SchemaHash == admin.SchemaHash {
			t.Fatal("restricted snapshot disclosed project usage or shared ETag")
		}
	}
}
