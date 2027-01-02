package projectmodel

import (
	"strings"
	"testing"

	definitioncontract "github.com/domainry/domainry-runtime/runtime/domain/definition/contract"
)

func validModelJSON() string {
	return `{
  "schema_version":"1",
  "project":{"key":"crm","name":"CRM","default_locale":"zh-CN","time_zone":"Asia/Shanghai","initial_tenant_administrator_role":"administrator"},
  "objects":{"customer":{"name":"Customer","description":"","fields":{"name":"text!"}}},
  "roles":{"administrator":{"name":"Administrator","permissions":["customer.read;all"]}},
  "identity_profiles":{}
}`
}

func TestDecodeAcceptsOnlyMinimalClosedModel(t *testing.T) {
	model, err := Decode([]byte(validModelJSON()))
	if err != nil {
		t.Fatal(err)
	}
	if model.Objects["customer"].Key != "customer" || model.Roles["administrator"].Key != "administrator" {
		t.Fatalf("map identities were not materialized: %#v", model)
	}
	objects, err := RuntimeObjects(model)
	if err != nil || len(objects) != 1 || len(objects[0].Fields) != 1 || objects[0].Fields[0].Key != "name" {
		t.Fatalf("runtime objects=%#v err=%v", objects, err)
	}
	first, err := ContentHash(model)
	if err != nil || first == "" {
		t.Fatalf("hash=%q err=%v", first, err)
	}
	second, err := ContentHash(model)
	if err != nil || second != first {
		t.Fatalf("hash changed: %q != %q (%v)", second, first, err)
	}
}

func TestDecodeAcceptsIdentityOnlyModelWithoutBusinessObjects(t *testing.T) {
	model, err := Decode([]byte(`{
  "schema_version":"1",
  "project":{"key":"identity_shell","name":"Identity Shell","time_zone":"UTC","initial_tenant_administrator_role":"administrator"},
  "objects":{},
  "roles":{"administrator":{"name":"Administrator","permissions":[]}},
  "identity_profiles":{}
}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(model.Objects) != 0 || model.Project.InitialTenantAdministratorRole != "administrator" {
		t.Fatalf("model = %#v", model)
	}
}

func TestRuntimeObjectsPreserveCompactJSONArrayShape(t *testing.T) {
	model, err := Decode([]byte(strings.Replace(validModelJSON(), `"name":"text!"`, `"name":"text!","recipients":"json!;shape=array;sensitive"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := RuntimeObjects(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range objects[0].Fields {
		if field.Key == "recipients" {
			if field.Type != "json" || field.Config["json_shape"] != "array" || !field.Sensitive {
				t.Fatalf("array field was not projected to Runtime: %#v", field)
			}
			return
		}
	}
	t.Fatal("recipients field was not projected")
}

func TestRuntimeObjectsResolveIdentityOrganizationUnitRelation(t *testing.T) {
	model, err := Decode([]byte(strings.Replace(
		validModelJSON(),
		`"objects":{"customer":{"name":"Customer","description":"","fields":{"name":"text!"}}}`,
		`"objects":{"customer":{"name":"Customer","description":"","fields":{"name":"text!"}},"site":{"name":"Site","fields":{"organization_unit":"relation!->organization_unit"}}}`,
		1,
	)))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := RuntimeObjects(model)
	if err != nil {
		t.Fatal(err)
	}
	for _, object := range objects {
		if object.Key != "site" {
			continue
		}
		for _, field := range object.Fields {
			if field.Key == "organization_unit" {
				if field.Validation.Target != definitioncontract.IdentityOrganizationUnitObjectKey {
					t.Fatalf("organization unit relation target=%q", field.Validation.Target)
				}
				return
			}
		}
	}
	t.Fatal("site.organization_unit was not compiled")
}

func TestProjectObjectReferencePermissionRequiresDeclaredDisplay(t *testing.T) {
	source := strings.Replace(validModelJSON(), `"objects":{`, `"objects":{"visit":{"name":"Visit","fields":{"contact":"relation->customer"}} ,`, 1)
	source = strings.Replace(source, `"permissions":["customer.read;all"]`, `"permissions":["customer.read;all","visit.read;all"],"reference_permissions":[{
		"source_object_key":"visit","relation_field_key":"contact","target_object_key":"customer","mode":"selected_fields","display_fields":["name"]}]`, 1)
	if _, err := Decode([]byte(source)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ from, to, field string }{
		{`["name"]`, `["missing"]`, "display_fields/0"},
		{`["name"]`, `[]`, "display_fields"},
		{`"selected_fields"`, `"bogus"`, "mode"},
	} {
		if _, err := Decode([]byte(strings.Replace(source, tc.from, tc.to, 1))); err == nil ||
			!strings.Contains(err.Error(), "/roles/administrator/reference_permissions/0/"+tc.field) {
			t.Errorf("invalid %s accepted or mislocated: %v", tc.field, err)
		}
	}
}

func TestProjectIdentityUserReferencePermissions(t *testing.T) {
	source := strings.Replace(validModelJSON(), `"name":"text!"`, `"contact":"relation->identity_user"`, 1)
	source = strings.Replace(source, `"permissions":["customer.read;all"]`, `"permissions":["customer.read;all"],"reference_permissions":[{
		"source_object_key":"customer","relation_field_key":"contact","target_object_key":"identity_user","mode":"selected_fields","display_fields":["name"]}]`, 1)
	model, err := Decode([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	objects, err := RuntimeObjects(model)
	if err != nil || len(objects) != 1 || len(objects[0].ProjectRelations) != 0 || objects[0].Fields[0].Validation.Target != "identity_user" {
		t.Fatalf("identity relation became a local object: %+v %v", objects, err)
	}
	for _, tc := range []struct{ from, to, pointer string }{
		{`["name"]`, `["email"]`, "/roles/administrator/reference_permissions/0/display_fields/0"},
		{`["name"]`, `[]`, "/roles/administrator/reference_permissions/0/display_fields"},
		{`"selected_fields"`, `"bogus"`, "/roles/administrator/reference_permissions/0/mode"},
		{`"relation_field_key":"contact"`, `"relation_field_key":"missing"`, "/roles/administrator/reference_permissions/0"},
		{`"objects":{`, `"objects":{"identity_user":{"name":"Local","fields":{"name":"text"}},`, "/objects/identity_user"},
		{`"objects":{`, `"objects":{"identity_organization_unit":{"name":"Local","fields":{"name":"text"}},`, "/objects/identity_organization_unit"},
	} {
		if _, err := Decode([]byte(strings.Replace(source, tc.from, tc.to, 1))); err == nil || !strings.Contains(err.Error(), tc.pointer) {
			t.Errorf("input %q: %v, want pointer %s", tc.to, err, tc.pointer)
		}
	}
}

func TestDecodeRejectsDuplicateUnknownBehaviorAndPresentationFields(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "duplicate", raw: `{"schema_version":"1","schema_version":"1"}`, want: "project_model.duplicate_key"},
		{name: "unknown behavior", raw: strings.Replace(validModelJSON(), `"identity_profiles":{}`, `"identity_profiles":{},"reports":{}`, 1), want: `unknown field "reports"`},
		{name: "frontend ux", raw: strings.Replace(validModelJSON(), `"description":""`, `"description":"","ux":{"display":{"title_field":"name"}}`, 1), want: `unknown field "ux"`},
		{name: "trailing", raw: validModelJSON() + `{}`, want: "project_model.trailing_value"},
		{name: "wrong version", raw: strings.Replace(validModelJSON(), `"schema_version":"1"`, `"schema_version":"2"`, 1), want: "project_model.schema_version_unsupported"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := Decode([]byte(test.raw)); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err=%v want=%q", err, test.want)
			}
		})
	}
}

func TestValidateCrossChecksCodePermissionCatalog(t *testing.T) {
	model, err := Decode([]byte(validModelJSON()))
	if err != nil {
		t.Fatal(err)
	}
	if err := Validate(model, map[string]bool{"customer.read": true}); err != nil {
		t.Fatalf("known permission rejected: %v", err)
	}
	if err := Validate(model, map[string]bool{}); err == nil || !strings.Contains(err.Error(), "project_model.permission_unknown") {
		t.Fatalf("unknown permission err=%v", err)
	}
}

func TestValidateRejectsRuntimeOwnedObjectKeys(t *testing.T) {
	_, err := Decode([]byte(strings.Replace(validModelJSON(), `"customer":{`, `"record_timer":{`, 1)))
	if err == nil || !strings.Contains(err.Error(), "project_model.object_key_reserved") {
		t.Fatalf("reserved object err=%v", err)
	}
}

func TestValidateRejectsDirectGrantOutsideExecutableCapabilities(t *testing.T) {
	raw := strings.Replace(validModelJSON(), `"description":""`, `"description":"","capabilities":{"read":true},"direct_grant_capabilities":{"create":true}`, 1)
	if _, err := Decode([]byte(raw)); err == nil || !strings.Contains(err.Error(), "project_model.direct_grant_capability_not_executable") {
		t.Fatalf("direct grant outside executable capabilities err=%v", err)
	}
}
