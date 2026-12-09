package objectquery

import (
	"path/filepath"
	"testing"
	"time"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectquerycontract "github.com/domainry/domainry-runtime/runtime/domain/objectquery/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	reportcontract "github.com/domainry/domainry-runtime/runtime/domain/report/contract"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
)

func TestCrossTenantAggregateIsExplicitAndTenantReportsRemainIsolated(t *testing.T) {
	store, err := database.OpenContext(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "cross-tenant.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().ExecContext(t.Context(), `CREATE TABLE sale (tenant_id TEXT NOT NULL, id TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, sold_at INTEGER, amount INTEGER, UNIQUE(tenant_id,id))`); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		tenant, id string
		soldAt     int64
		amount     int
	}{
		{"a", "1", time.Date(2026, 8, 1, 14, 30, 0, 0, time.UTC).UnixMilli(), 10},
		{"b", "2", time.Date(2026, 8, 1, 15, 15, 0, 0, time.UTC).UnixMilli(), 20},
	} {
		if _, err := store.DB().ExecContext(t.Context(), `INSERT INTO sale VALUES (?,?,?,?,?,?)`, row.tenant, row.id, row.soldAt, row.soldAt, row.soldAt, row.amount); err != nil {
			t.Fatal(err)
		}
	}
	object := definitionmodel.ObjectSchema{Key: "sale", Fields: []definitionmodel.FieldSchema{{Key: "sold_at", Type: "datetime"}, {Key: "amount", Type: "integer"}}}
	schema := querymodel.Schema{SQL: `SELECT s.tenant_id AS tenant_id, date_bucket('hour', s.sold_at) AS business_hour, SUM(s.amount) AS total FROM sale s GROUP BY s.tenant_id, date_bucket('hour', s.sold_at) LIMIT 10`, TimeZone: "Asia/Tokyo", SourceObjects: []string{"sale"}, ResultSchema: []querymodel.ResultColumn{{Key: "tenant_id", Type: "text", Kind: "dimension"}, {Key: "business_hour", Type: "datetime", Kind: "dimension"}, {Key: "total", Type: "integer", Kind: "measure"}}}
	plan, err := reportcontract.CompileReportObjectSQL(schema, map[string]definitionmodel.ObjectSchema{"sale": object})
	if err != nil {
		t.Fatal(err)
	}
	request := objectquerycontract.ExecutionRequest{TenantID: "a", Plan: plan, Objects: map[string]definitionmodel.ObjectSchema{"s": object}, Queries: map[string]recordmodel.RecordListQuery{"s": {AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted, SelectFields: plan.Sources[0].Fields}}, Pagination: recordmodel.CursorPage("", plan.Limit, false)}
	executor := NewSQLStore(store)
	tenant, err := executor.ExecuteObjectQuery(t.Context(), request)
	if err != nil || len(tenant.Rows) != 1 || tenant.Rows[0]["tenant_id"] != "a" {
		t.Fatalf("tenant=%#v err=%v", tenant.Rows, err)
	}
	request.CrossTenantAggregate = true
	global, err := executor.ExecuteObjectQuery(t.Context(), request)
	if err != nil || len(global.Rows) != 2 || global.Rows[0]["business_hour"] != "2026-08-01T23:00:00+09:00" || global.Rows[1]["business_hour"] != "2026-08-02T00:00:00+09:00" {
		t.Fatalf("global=%#v err=%v", global.Rows, err)
	}
}
