package integrationtest

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type projectWriteFixture struct {
	t    *testing.T
	app  composition.RuntimeApplications
	user principalmodel.Principal
}

func newProjectWriteFixture(t *testing.T, source string, handlers ...runtimeext.BusinessHandler) projectWriteFixture {
	t.Helper()
	return projectWithExtensions(t, source, runtimeext.ProjectExtensions{BusinessHandlers: handlers})
}

func projectWithExtensions(t *testing.T, source string, extensions runtimeext.ProjectExtensions) projectWriteFixture {
	t.Helper()
	app, objects := projectApplicationFixture(t, source, extensions)
	return projectWriterFixture(t, app, objects, extensions)
}

func projectWriterFixture(t *testing.T, app composition.RuntimeApplications, objects []definitionmodel.ObjectSchema, extensions runtimeext.ProjectExtensions) projectWriteFixture {
	t.Helper()
	var perms []string
	b := accessfixture.Bundle{Key: "project_writer"}
	for _, o := range objects {
		for _, op := range []string{"create", "read", "update", "delete", "import"} {
			perms = append(perms, o.Key+"."+op)
		}
		for _, f := range o.Fields {
			b.FieldPolicies = append(b.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: o.Key, FieldKey: f.Key, Read: true, Write: true})
		}
	}
	for _, h := range extensions.BusinessHandlers {
		perms = append(perms, h.Descriptor().ActionKey)
	}
	b.Permissions = perms
	b.DataPolicies = accessfixture.DataPoliciesForPermissions(perms, "all")
	actor := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: "clerk", RoleKey: b.Key, OrgID: "sales"}}, b)
	return projectWriteFixture{t, app, actor}
}

func (f projectWriteFixture) create(key string, data map[string]any) string {
	f.t.Helper()
	r, err := f.app.Records.CreateRecord(f.t.Context(), key, data, f.user)
	if err != nil {
		f.t.Fatalf("create %s: %s %v %v", key, apperror.CodeOf(err), err, apperror.ParamsOf(err))
	}
	return r.RecordID
}

func (f projectWriteFixture) update(key, id string, data map[string]any) error {
	_, err := f.app.Records.UpdateRecord(f.t.Context(), key, id, data, f.user)
	return err
}

func (f projectWriteFixture) rows(key string) []recordmodel.Record {
	f.t.Helper()
	page, err := f.app.Records.ListRecords(f.t.Context(), key, recordmodel.RecordListQuery{}, f.user)
	if err != nil {
		f.t.Fatal(err)
	}
	return page.Items
}

func (f projectWriteFixture) expect(key, id, field string, want any) {
	f.t.Helper()
	r, err := f.app.Records.GetRecord(f.t.Context(), key, id, f.user)
	if err != nil || r.Data[field] != want {
		f.t.Fatalf("want %s.%s=%v got %+v %v", key, field, want, r, err)
	}
}
