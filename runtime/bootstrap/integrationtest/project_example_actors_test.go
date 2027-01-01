package integrationtest

import (
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	access "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func actorsFromModel(t *testing.T, f projectWriteFixture, objects []definitionmodel.ObjectSchema, model, writableRole string) func(tenant, role, userID string) principalmodel.Principal {
	t.Helper()
	// Use exactly the permissions declared by the project, with no implicit
	// create/update/delete permissions inherited from the test writer.
	source, err := projectmodel.Decode([]byte(model))
	if err != nil {
		t.Fatal(err)
	}
	return func(tenant, role, userID string) principalmodel.Principal {
		p := f.user.Principal
		p.TenantID, p.RoleKey, p.UserID = tenant, role, userID
		p.AccessBundle = nil
		policy := access.Bundle{Key: role}
		declared, ok := source.Roles[role]
		if !ok {
			t.Fatalf("unknown example role %q", role)
		}
		for _, permission := range declared.Permissions {
			if (permission.DataScope != identitysdk.DataScopeAll && permission.DataScope != identitysdk.DataScopeOwner) || permission.DataPolicy != nil {
				t.Fatalf("example fixture needs an explicit scoped policy for %s", permission.PermissionKey)
			}
			policy.Permissions = append(policy.Permissions, permission.PermissionKey)
			policy.DataPolicies = append(policy.DataPolicies, access.DataPoliciesForPermissions([]string{permission.PermissionKey}, permission.DataScope)...)
		}
		type fieldKey struct{ object, field string }
		overrides := make(map[fieldKey]projectmodel.RoleFieldPermission, len(declared.FieldPermissions))
		for _, rule := range declared.FieldPermissions {
			overrides[fieldKey{rule.ObjectKey, rule.FieldKey}] = rule
		}
		for _, obj := range objects {
			for _, field := range obj.Fields {
				grant := access.FieldPolicyFixture{ObjectKey: obj.Key, FieldKey: field.Key, Read: true, Write: role == writableRole}
				if rule, ok := overrides[fieldKey{obj.Key, field.Key}]; ok {
					grant.Read, grant.Write, grant.Export = rule.Read, rule.Write, rule.Export
					grant.Masked, grant.Reason, grant.AuditDenial = rule.Masked, rule.Reason, rule.AuditDenial
				}
				policy.FieldPolicies = append(policy.FieldPolicies, grant)
			}
		}
		return access.Attach(principalmodel.Principal{Principal: p}, policy)
	}
}
