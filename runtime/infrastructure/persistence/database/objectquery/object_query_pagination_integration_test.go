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

func TestObjectQueryRuntimePaginationTraversesPastImplicitCompilerLimit(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{
		DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "read-query-pagination.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err = store.DB().ExecContext(t.Context(), `CREATE TABLE task (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant_id TEXT NOT NULL,
		task_id TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		deleted INTEGER NOT NULL DEFAULT 0,
		ext_info TEXT NOT NULL DEFAULT '{}',
		title TEXT
	)`); err != nil {
		t.Fatal(err)
	}
	for _, row := range [][]any{{"task-1", "Alpha"}, {"task-2", "Beta"}, {"task-3", "Gamma"}} {
		if _, err = store.DB().ExecContext(t.Context(),
			`INSERT INTO task (tenant_id,task_id,created_at,updated_at,title) VALUES ('tenant-a',?,?,?,?)`,
			row[0], 1, 1, row[1]); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := queryobjectsql.Compile(querymodel.Schema{
		SQL: `SELECT t.record_id AS task_id, t.title AS title FROM task t ORDER BY task_id`,
	}, map[string]queryengine.Object{"task": {Key: "task", Fields: []queryengine.Field{{Key: "title", Type: "text"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.ExplicitLimit {
		t.Fatal("test query unexpectedly has an authored limit")
	}
	// Keep the fixture small while reproducing the former failure exactly: the
	// compiler's implicit total cap is smaller than the authorized relation.
	plan.Limit = 2
	object := definitionmodel.ObjectSchema{Key: "task", Fields: []definitionmodel.FieldSchema{{Key: "title", Type: "text"}}}
	query := recordmodel.RecordListQuery{
		AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted,
		SelectFields:      append([]string(nil), plan.Sources[0].Fields...),
	}
	request := objectquerycontract.ExecutionRequest{
		TenantID: "tenant-a", PaginationOwnsLimit: true, Plan: plan,
		Objects: map[string]definitionmodel.ObjectSchema{"t": object},
		Queries: map[string]recordmodel.RecordListQuery{"t": query},
	}
	executor := NewSQLStore(store)
	request.Pagination = recordmodel.OffsetPage(2, 2)
	offset, err := executor.ExecuteObjectQuery(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if offset.PageInfo.Offset == nil || offset.PageInfo.Offset.Total != 3 || len(offset.Rows) != 1 ||
		offset.Rows[0]["task_id"] != "task-3" {
		t.Fatalf("offset=%#v", offset)
	}
	request.Pagination = recordmodel.CursorPage("", 2, true)
	first, err := executor.ExecuteObjectQuery(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if first.PageInfo.Cursor == nil || !first.PageInfo.Cursor.HasNext || first.PageInfo.Cursor.Total == nil ||
		*first.PageInfo.Cursor.Total != 3 || len(first.Rows) != 2 {
		t.Fatalf("first=%#v", first)
	}
	request.Pagination = recordmodel.CursorPage(first.PageInfo.Cursor.NextCursor, 2, false)
	second, err := executor.ExecuteObjectQuery(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if second.PageInfo.Cursor == nil || second.PageInfo.Cursor.HasNext || len(second.Rows) != 1 ||
		second.Rows[0]["task_id"] != "task-3" {
		t.Fatalf("second=%#v", second)
	}
}
