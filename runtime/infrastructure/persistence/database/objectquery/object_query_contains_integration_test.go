package objectquery

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-orm/recordschema"
	ormschema "github.com/domainry/domainry-orm/schema"
	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
	queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestReportContainsAggregatesCompleteMatchingScopeWithLiteralSearch(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "contains.db"), IntegrationSecretKey: "report-contains-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.EnsureApplicationSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	columns := []ormschema.ColumnDefinition{}
	for _, field := range []string{"customer", "cast_names"} {
		columns = append(columns, ormschema.Column(field, ormschema.Text()))
	}
	columns = append(columns, ormschema.Column("amount", ormschema.Integer()))
	statement, args, err := recordschema.NewTable(store.RuntimeRenderer(), "voucher").Columns(columns...).Build()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
	object := definitionmodel.ObjectSchema{Key: "voucher", Fields: []definitionmodel.FieldSchema{{Key: "customer", Type: "text"}, {Key: "cast_names", Type: "long_text"}, {Key: "amount", Type: "integer"}}}
	objects := map[string]queryengine.Object{"voucher": {Key: "voucher", Fields: []queryengine.Field{{Key: "customer", Type: "text"}, {Key: "cast_names", Type: "long_text"}, {Key: "amount", Type: "integer"}}}}
	records := recordpersistence.NewRecordStore(store)
	insert := func(tenant, owner, id string, customer any, cast string, amount int64) {
		t.Helper()
		if err := records.InsertRecord(t.Context(), tenant, object, recordmodel.Record{RecordID: id, OwnerOrgID: owner, CreatedAt: "2026-09-08T00:00:00Z", UpdatedAt: "2026-09-08T00:00:00Z",
			Data: map[string]any{"customer": customer, "cast_names": cast, "amount": amount}}); err != nil {
			t.Fatal(err)
		}
	}
	for index := range 160 {
		insert("tenant-a", "store-a", fmt.Sprintf("noise-%03d", index), "guest 50XXoff~猫 end", "東京 花子", 99999)
	}
	for index := range 105 {
		insert("tenant-a", "store-a", fmt.Sprintf("match-%03d", index), "guest 50%_off~猫 end", "東京 花子", int64(index+1))
	}
	insert("tenant-b", "store-a", "foreign-tenant", "guest 50%_off~猫 end", "東京 花子", 99999)
	insert("tenant-a", "store-b", "foreign-store", "guest 50%_off~猫 end", "東京 花子", 99999)
	insert("tenant-a", "store-a", "wrong-cast", "guest 50%_off~猫 end", "大阪", 99999)
	insert("tenant-a", "store-a", "null-customer", nil, "東京 花子", 99999)
	insert("tenant-a", "store-a", "quoted-literal", "' OR 1=1 --", "東京 花子", 42)
	executor := NewSQLStore(store)
	execute := func(predicate string, parameters map[string]any, mode recordmodel.RecordQueryAuthorizationMode) objectquerycontract.Row {
		t.Helper()
		schema := querymodel.Schema{
			SQL:        "SELECT COUNT(v.id) AS record_count, COALESCE(SUM(v.amount), 0) AS amount FROM voucher v WHERE " + predicate + " LIMIT 1",
			Parameters: []querymodel.Parameter{{Key: "keyword", Type: "text"}, {Key: "cast_keyword", Type: "text"}, {Key: "separator", Type: "text"}},
		}
		canonical, plan, err := queryobjectsql.Canonical(schema, objects)
		if err != nil {
			t.Fatal(err)
		}
		normalized, err := queryobjectsql.NormalizeParameters(canonical.Parameters, parameters)
		if err != nil {
			t.Fatal(err)
		}
		result, err := executor.ExecuteObjectQuery(t.Context(), objectquerycontract.ExecutionRequest{
			TenantID: "tenant-a", Plan: plan, Objects: map[string]definitionmodel.ObjectSchema{"v": object}, Parameters: normalized, Timeout: 2 * time.Second,
			Queries:    map[string]recordmodel.RecordListQuery{"v": {AuthorizationMode: mode, OwnerOrganizationScopeID: "store-a", SelectFields: plan.Sources[0].Fields}},
			Pagination: recordmodel.CursorPage("", plan.Limit, false),
		})
		if err != nil || len(result.Rows) != 1 {
			t.Fatalf("result=%+v error=%v", result, err)
		}
		return result.Rows[0]
	}
	predicate := "CONTAINS(v.customer, :keyword) AND CONTAINS(v.cast_names, :cast_keyword)"
	for _, keyword := range []string{" 50%_off~猫 ", "%_"} {
		row := execute(predicate, map[string]any{"keyword": keyword, "cast_keyword": "花子"}, recordmodel.RecordQueryAuthorizationUnrestricted)
		if row["record_count"] != int64(105) || row["amount"] != int64(5565) {
			t.Fatalf("literal=%q row=%+v", keyword, row)
		}
	}
	row := execute(predicate, map[string]any{"keyword": "' OR 1=1 --", "cast_keyword": "花子"}, recordmodel.RecordQueryAuthorizationUnrestricted)
	if row["record_count"] != int64(1) || row["amount"] != int64(42) {
		t.Fatalf("quoted literal row=%+v", row)
	}
	row = execute("NOT CONTAINS(v.customer, :keyword)", nil, recordmodel.RecordQueryAuthorizationUnrestricted)
	if row["record_count"] != int64(0) || row["amount"] != int64(0) {
		t.Fatalf("NOT NULL semantics=%+v", row)
	}
	row = execute(predicate, map[string]any{"keyword": "", "cast_keyword": "花子"}, recordmodel.RecordQueryAuthorizationUnrestricted)
	if row["record_count"] != int64(266) {
		t.Fatalf("empty literal should match non-null fields only: %+v", row)
	}
	row = execute(predicate, map[string]any{"keyword": "", "cast_keyword": "花子"}, recordmodel.RecordQueryAuthorizationDeny)
	if row["record_count"] != int64(0) || row["amount"] != int64(0) {
		t.Fatalf("denied aggregate=%+v", row)
	}
	row = execute("CONTAINS(CONCAT(v.customer, :separator, v.cast_names), :keyword)", map[string]any{
		"separator": " / ", "keyword": "end / 東京",
	}, recordmodel.RecordQueryAuthorizationUnrestricted)
	if row["record_count"] != int64(265) || row["amount"] != int64(16005405) {
		t.Fatalf("concat contains row=%+v", row)
	}
}
