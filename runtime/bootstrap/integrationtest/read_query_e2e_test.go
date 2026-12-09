package integrationtest

import (
	"path/filepath"
	"testing"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	querymodel "github.com/domainry/domainry-query-sdk/model"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	runtimetestkit "github.com/domainry/domainry-runtime/runtime/bootstrap/testkit"
	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	readquerymodel "github.com/domainry/domainry-runtime/runtime/domain/readquery/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func TestRegisteredReadQueryUsesCurrentIdentityTypedRowsAndOpaqueCursor(t *testing.T) {
	store, err := persistence.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "read-query.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.EnsureRuntimeSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	object := definitionmodel.ObjectSchema{Key: "work_item", Fields: []definitionmodel.FieldSchema{
		{Key: "title", Type: "text", Required: true}, {Key: "status", Type: "text", Required: true}, {Key: "assigned_user_id", Type: "user", Required: true},
	}}
	planToProduceCreateTable(t, store, object)
	definition := runtimeext.ReadQueryDefinition{Key: "my_open_work", Query: querymodel.Schema{
		SQL:        `SELECT w.record_id AS work_id, w.title AS title FROM work_item w WHERE w.assigned_user_id = :__subject_user_id AND w.status IN (:statuses) ORDER BY title LIMIT 10`,
		Parameters: []querymodel.Parameter{{Key: "statuses", Type: "text", List: true, Required: true}},
	}}
	services := runtimetestkit.NewRuntimeServices(t.Context(), runtimetestkit.RuntimeServicesConfig{
		ProjectKey: "read-query", Name: "Read Query", Objects: []definitionmodel.ObjectSchema{object}, ReadQueries: []runtimeext.ReadQueryDefinition{definition}, Integrations: connectormodel.IntegrationSchema{}, Store: store,
	})
	fields := []accessfixture.FieldPolicyFixture{}
	for _, key := range []string{"title", "status", "assigned_user_id"} {
		fields = append(fields, accessfixture.FieldPolicyFixture{ObjectKey: object.Key, FieldKey: key, Read: true, Write: true})
	}
	bundle := accessfixture.Bundle{
		Key: "worker", Permissions: []string{"work_item.read", "work_item.create"},
		DataPolicies: accessfixture.DataPoliciesForPermissions([]string{"work_item.read", "work_item.create"}, "all"), FieldPolicies: fields,
	}
	principal := accessfixture.Attach(principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant-primary", UserID: "user-1", RoleKey: "worker", OrgID: "sales"}}, bundle)
	for _, row := range []map[string]any{
		{"title": "Alpha", "status": "open", "assigned_user_id": "user-1"},
		{"title": "Beta", "status": "open", "assigned_user_id": "user-1"},
		{"title": "Closed", "status": "closed", "assigned_user_id": "user-1"},
		{"title": "Other", "status": "open", "assigned_user_id": "user-2"},
	} {
		if _, err := services.Applications().Records.CreateRecord(t.Context(), object.Key, row, principal); err != nil {
			t.Fatal(err)
		}
	}
	readQueries := services.Applications().ReadQueries
	first, err := readQueries.Execute(t.Context(), definition.Key, readquerymodel.Request{Parameters: map[string]any{"statuses": []string{"open"}}, Pagination: recordmodel.CursorPage("", 1, true)}, principal)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Rows) != 1 || first.Rows[0]["title"] != "Alpha" || first.PageInfo.Cursor == nil || !first.PageInfo.Cursor.HasNext || first.PageInfo.Cursor.Total == nil || *first.PageInfo.Cursor.Total != 2 {
		t.Fatalf("first=%#v", first)
	}
	second, err := readQueries.Execute(t.Context(), definition.Key, readquerymodel.Request{Parameters: map[string]any{"statuses": []string{"open"}}, Pagination: recordmodel.CursorPage(first.PageInfo.Cursor.NextCursor, 1, false)}, principal)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Rows) != 1 || second.Rows[0]["title"] != "Beta" || second.PageInfo.Cursor == nil || second.PageInfo.Cursor.HasNext || second.PageInfo.Cursor.Total == nil || *second.PageInfo.Cursor.Total != 2 {
		t.Fatalf("second=%#v", second)
	}
	if _, err := readQueries.Execute(t.Context(), definition.Key, readquerymodel.Request{Parameters: map[string]any{"statuses": []string{"open"}, "__subject_user_id": "user-2"}, Pagination: recordmodel.OffsetPage(1, 10)}, principal); err == nil {
		t.Fatal("caller overrode reserved identity parameter")
	}
}
