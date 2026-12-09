package objectquery

import (
	"path/filepath"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
	queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestObjectQueryExecutesTypedListINAndRLSScopedExistsAcrossCursorPages(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "exists.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, statement := range []string{
		`CREATE TABLE sale (id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, sale_id TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0, ext_info TEXT NOT NULL DEFAULT '{}', owner_org_id TEXT)`,
		`CREATE TABLE payment (id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, payment_id TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, deleted INTEGER NOT NULL DEFAULT 0, ext_info TEXT NOT NULL DEFAULT '{}', owner_org_id TEXT, sale_id TEXT, kind TEXT)`,
	} {
		if _, err := store.DB().ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range [][]any{{"tenant-a", "s1"}, {"tenant-a", "s2"}, {"tenant-a", "s3"}, {"tenant-b", "s1"}} {
		if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sale (tenant_id,sale_id,created_at,updated_at,owner_org_id) VALUES (?,?,?,?,?)`, row[0], row[1], 1, 1, "sales"); err != nil {
			t.Fatal(err)
		}
	}
	for _, row := range [][]any{
		{"tenant-a", "p1", "allowed", "s1", "cash"},
		{"tenant-a", "p2", "allowed", "s2", "card"},
		{"tenant-a", "p3", "allowed", "s3", "cash"},
		{"tenant-a", "p4", "denied", "s2", "cash"},
		{"tenant-b", "p5", "allowed", "s1", "cash"},
	} {
		if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO payment (tenant_id,payment_id,created_at,updated_at,owner_org_id,sale_id,kind) VALUES (?,?,?,?,?,?,?)`, row[0], row[1], 1, 1, row[2], row[3], row[4]); err != nil {
			t.Fatal(err)
		}
	}
	schema := querymodel.Schema{
		SQL:        `SELECT s.record_id AS sale_id FROM sale s WHERE EXISTS (SELECT 1 FROM payment p WHERE p.sale_id = s.record_id AND p.kind IN (:kinds)) ORDER BY sale_id LIMIT 10`,
		Parameters: []querymodel.Parameter{{Key: "kinds", Type: "text", List: true, Required: true}},
	}
	portable := map[string]queryengine.Object{
		"sale":    {Key: "sale"},
		"payment": {Key: "payment", Fields: []queryengine.Field{{Key: "sale_id", Type: "relation", RelationTarget: "sale", RelationCardinality: "many_to_one"}, {Key: "kind", Type: "text"}}},
	}
	plan, err := queryobjectsql.Compile(schema, portable)
	if err != nil {
		t.Fatal(err)
	}
	parameters, err := queryobjectsql.NormalizeDeclaredParameters(plan.Parameters, map[string]any{"kinds": []string{"cash"}})
	if err != nil {
		t.Fatal(err)
	}
	objects := map[string]definitionmodel.ObjectSchema{
		"s": {Key: "sale"},
		"p": {Key: "payment", Fields: []definitionmodel.FieldSchema{{Key: "sale_id", Type: "relation"}, {Key: "kind", Type: "text"}}},
	}
	queries := map[string]recordmodel.RecordListQuery{
		"s": {AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, SelectFields: plan.Sources[0].Fields},
		"p": {AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, OwnerOrganizationScopeID: "allowed", SelectFields: plan.Sources[1].Fields},
	}
	executor := NewSQLStore(store)
	first, err := executor.ExecuteObjectQuery(t.Context(), objectquerycontract.ExecutionRequest{TenantID: "tenant-a", Plan: plan, Objects: objects, Queries: queries, Parameters: parameters, Pagination: recordmodel.CursorPage("", 1, true)})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Rows) != 1 || first.Rows[0]["sale_id"] != "s1" || first.PageInfo.Cursor == nil || !first.PageInfo.Cursor.HasNext || first.PageInfo.Cursor.Total == nil || *first.PageInfo.Cursor.Total != 2 {
		t.Fatalf("first=%#v", first)
	}
	second, err := executor.ExecuteObjectQuery(t.Context(), objectquerycontract.ExecutionRequest{TenantID: "tenant-a", Plan: plan, Objects: objects, Queries: queries, Parameters: parameters, Pagination: recordmodel.CursorPage(first.PageInfo.Cursor.NextCursor, 1, true)})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Rows) != 1 || second.Rows[0]["sale_id"] != "s3" || second.PageInfo.Cursor == nil || second.PageInfo.Cursor.HasNext || second.PageInfo.Cursor.Total == nil || *second.PageInfo.Cursor.Total != 2 {
		t.Fatalf("second=%#v", second)
	}
}
