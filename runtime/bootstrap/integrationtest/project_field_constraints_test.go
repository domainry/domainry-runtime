package integrationtest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	recordapplication "github.com/domainry/domainry-runtime/runtime/application/record"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	projectvalidation "github.com/domainry/domainry-runtime/runtime/domain/project/validation"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func projectFieldFixture(t *testing.T, source string, policies ...runtimeext.RecordPolicySet) (*recordapplication.RecordApplicationService, definitionmodel.ObjectSchema, principalmodel.Principal) {
	t.Helper()
	app, objects := projectApplicationFixture(t, source, runtimeext.ProjectExtensions{Definitions: runtimeext.ProjectDefinitions{RecordPolicies: policies}})
	return app.Records, objects[0], projectFieldActor(objects[0], "tenant-primary")
}

func projectApplicationFixture(t *testing.T, source string, extensions runtimeext.ProjectExtensions) (composition.RuntimeApplications, []definitionmodel.ObjectSchema) {
	t.Helper()
	app, objects, _ := projectApplicationWithStore(t, source, extensions)
	return app, objects
}

func projectApplicationWithStore(t *testing.T, source string, extensions runtimeext.ProjectExtensions) (composition.RuntimeApplications, []definitionmodel.ObjectSchema, *persistence.RuntimeStore) {
	t.Helper()
	return projectApplicationAtSQLite(t, source, extensions, filepath.Join(t.TempDir(), "constraints.db"))
}

func projectApplicationAtSQLite(t *testing.T, source string, extensions runtimeext.ProjectExtensions, path string) (composition.RuntimeApplications, []definitionmodel.ObjectSchema, *persistence.RuntimeStore) {
	t.Helper()
	model, err := projectmodel.Decode([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	registry := runtimeext.NewProjectExtensionRegistry()
	if err := registry.RegisterProjectExtensions(extensions); err != nil {
		t.Fatal(err)
	}
	registry.Freeze()
	if err := projectvalidation.ValidateComposition(model, registry, nil); err != nil {
		t.Fatal(err)
	}
	compiled, err := projectmodel.Compile(model)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cfg := config.Config{DatabaseDriver: "sqlite", DBPath: path}
	for _, object := range compiled.Objects {
		if object.LedgerPolicy != nil {
			cfg.LedgerSigningKey = ledgerTestKey
			break
		}
	}
	store, err := persistence.OpenContext(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(ctx); err != nil {
		t.Fatal(err)
	}
	services := runtimetestkit.NewRuntimeServices(ctx, runtimetestkit.RuntimeServicesConfig{ProjectKey: compiled.ProjectKey, Name: compiled.ProjectName, Objects: compiled.Objects, ProjectExtensions: registry, Store: store})
	app := services.Applications()
	if errs := app.Actions.CatalogValidationErrors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	return app, compiled.Objects, store
}

func projectFieldActor(object definitionmodel.ObjectSchema, tenant string) principalmodel.Principal {
	return projectFieldUser(object, tenant, "user-1", "all")
}

func projectFieldUser(object definitionmodel.ObjectSchema, tenant, id string, scope identitysdk.DataScope) principalmodel.Principal {
	permissions := []string{}
	for _, action := range []string{"read", "create", "update", "export", "delete", "import"} {
		permissions = append(permissions, object.Key+"."+action)
	}
	bundle := accessfixture.Bundle{Key: "worker", Permissions: permissions, DataPolicies: accessfixture.DataPoliciesForPermissions(permissions, scope)}
	for _, field := range object.Fields {
		bundle.FieldPolicies = append(bundle.FieldPolicies, accessfixture.FieldPolicyFixture{ObjectKey: object.Key, FieldKey: field.Key, Read: true, Write: true, Export: true})
	}
	user := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: tenant, UserID: id, RoleKey: "worker", OrgID: "sales"}}, bundle)
	return user
}

func TestProjectFieldRulesOnSQLiteWrites(t *testing.T) {
	ctx := t.Context()
	records, object, user := projectFieldFixture(t, `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"code":"text!;min_length=2;max_length=4;pattern=^A","units":"integer!;min=1;max=5"}}},
 "roles":{"admin":{"name":"Admin","permissions":[]}},"identity_profiles":{}
 }`)
	valid := map[string]any{"code": "A单", "units": 2}
	saved, err := records.CreateRecord(ctx, object.Key, valid, user)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		field string
		value any
		code  string
	}{
		{"code", "A", "min_length"}, {"code", "ABCDE", "max_length"}, {"code", "BC", "invalid_format"}, {"units", 0, "numeric_min"}, {"units", 6, "numeric_max"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			data := maps.Clone(valid)
			data[tc.field] = tc.value
			want := "backend.validation." + tc.code
			if _, err := records.CreateRecord(ctx, object.Key, data, user); apperror.CodeOf(err) != want {
				t.Fatalf("create: %v", err)
			}
			if _, err := records.UpdateRecord(ctx, object.Key, saved.RecordID, map[string]any{tc.field: tc.value}, user); apperror.CodeOf(err) != want {
				t.Fatalf("update: %v", err)
			}
			got, err := records.GetRecord(ctx, object.Key, saved.RecordID, user)
			if err != nil || got.UpdatedAt != saved.UpdatedAt || got.Data["code"] != "A单" {
				t.Fatalf("read after rejection: %#v, %v", got, err)
			}
		})
	}
	if _, err := records.UpdateRecord(ctx, object.Key, saved.RecordID, map[string]any{"code": "A采购单", "units": 5}, user); err != nil {
		t.Fatal(err)
	}
}

const precisionProject = `{
 "schema_version":"1",
 "project":{"key":"orders","name":"Orders","time_zone":"UTC","initial_tenant_administrator_role":"admin"},
 "objects":{"purchase":{"name":"Purchase","fields":{"batch":"text!","amount":"currency!=9007199254740993.1235","rate":"percent!=1.225","units":"currency=2.5"},
 "field_policies":{
  "batch":{"indexed":true},
  "amount":{"indexed":true,"numeric":{"precision":19,"scale":3,"rounding":"half_even","currency_code":"CNY"}},
  "rate":{"numeric":{"precision":6,"scale":2,"rounding":"half_up"}},
  "units":{"numeric":{"precision":4,"scale":0,"rounding":"down"}}
 }}},
 "roles":{"admin":{"name":"Admin","permissions":[]}}}`

func TestProjectExactFieldPoliciesThroughSQLiteAndCSV(t *testing.T) {
	source := precisionProject
	records, obj, user := projectFieldFixture(t, source)
	ctx := t.Context()
	wantByID := map[string]string{}
	for _, tc := range []struct {
		raw  any
		want string
	}{
		{nil, "9007199254740993.124"}, {json.Number("9007199254740993.1245"), "9007199254740993.124"},
		{"9007199254740993.125", "9007199254740993.125"}, {"-0.0015", "-0.002"}, {"-10", "-10.000"}, {"0", "0.000"},
	} {
		data := map[string]any{"batch": "same"}
		if tc.raw != nil {
			data["amount"] = tc.raw
		}
		saved, err := records.CreateRecord(ctx, obj.Key, data, user)
		if err != nil {
			t.Fatal(err)
		}
		read, err := records.GetRecord(ctx, obj.Key, saved.RecordID, user)
		if err != nil || read.Data["amount"] != tc.want || read.Data["rate"] != "1.23" || read.Data["units"] != "2" {
			t.Fatalf("raw=%v got=%v err=%v", tc.raw, read.Data, err)
		}
		wantByID[saved.RecordID] = tc.want
	}
	for _, invalid := range []string{"9999999999999999.9995", "1e2147483647", "1e-2147483646"} {
		if _, err := records.CreateRecord(ctx, obj.Key, map[string]any{"batch": "same", "amount": invalid}, user); err == nil {
			t.Fatalf("accepted %s", invalid)
		}
	}
	sorted := recordmodel.RecordListQuery{Sort: []recordmodel.RecordSortRule{{Field: "amount", Direction: "asc"}}}
	page, err := records.ListRecords(ctx, obj.Key, sorted, user)
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for _, r := range page.Items {
		values = append(values, fmt.Sprint(r.Data["amount"]))
	}
	if got := strings.Join(values, ","); got != "-10.000,-0.002,0.000,9007199254740993.124,9007199254740993.124,9007199254740993.125" {
		t.Fatalf("sorted values=%s", got)
	}
	matching, err := records.ListRecords(ctx, obj.Key, recordmodel.RecordListQuery{Filters: map[string]any{"amount": "9007199254740993.125"}}, user)
	if err != nil || len(matching.Items) != 1 || matching.Items[0].Data["amount"] != "9007199254740993.125" {
		t.Fatalf("amount filter matched %d: %v", len(matching.Items), err)
	}
	exported, err := records.DispatchExportIdempotent(ctx, obj.Key, "orders-csv", recordapplication.RecordExportOptions{Fields: []string{"amount", "rate"}, Query: sorted}, user)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkExactExport(exported.Content, wantByID); err != nil {
		t.Fatalf("export: %v, csv=%q", err, exported.Content)
	}
}

func checkExactExport(content []byte, amounts map[string]string) error {
	rows, err := csv.NewReader(bytes.NewReader(content)).ReadAll()
	if err != nil {
		return err
	}
	if len(rows) != len(amounts)+1 || len(rows[0]) != 5 || strings.Join(rows[0], ",") != "id,created_at,updated_at,amount,rate" {
		return fmt.Errorf("unexpected columns or record count")
	}
	remaining := maps.Clone(amounts)
	for _, row := range rows[1:] {
		want, found := remaining[row[0]]
		if !found || row[3] != want || row[4] != "1.23" {
			return fmt.Errorf("unexpected record or values for %q: amount=%q rate=%q", row[0], row[3], row[4])
		}
		delete(remaining, row[0])
	}
	return nil
}

func TestExactExportChecksValuesByRecordAndColumn(t *testing.T) {
	const header = "id,created_at,updated_at,amount,rate\n"
	const first = "a,2027-01-02T00:31:11.237Z,2027-01-02T00:31:11.237Z,0.000,1.23\n"
	const second = "b,2027-01-02T00:31:11.241Z,2027-01-02T00:31:11.241Z,-0.002,1.23\n"
	want := map[string]string{"a": "0.000", "b": "-0.002"}
	if err := checkExactExport([]byte(header+second+first), want); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		first, first + first, first + strings.Replace(second, ",1.23", ",1.24", 1),
		strings.Replace(first, ",0.000", ",-0.002", 1) + strings.Replace(second, ",-0.002", ",0.000", 1),
	} {
		if err := checkExactExport([]byte(header+body), want); err == nil {
			t.Fatalf("invalid export accepted: %q", body)
		}
	}
}
