package objectquery

import (
	"strings"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
)

func TestReportObjectSQLKeysetPageUsesStableCompositeCursorWithoutOffset(t *testing.T) {
	args := []any{}
	emitter := objectQueryEmitter{dialect: objectSQLGoldenDialect{driver: "sqlite"}, profile: objectQueryTestEngineProfile("sqlite"), args: &args}
	plan := querymodel.Plan{
		Sources: []querymodel.Source{{Alias: "l"}},
		Projections: []querymodel.Projection{
			{Alias: "created_at", Expression: querymodel.Expression{Kind: "field", Alias: "l", FieldKey: "created_at"}},
			{Alias: "id", Expression: querymodel.Expression{Kind: "field", Alias: "l", FieldKey: "id"}},
		},
		OrderBy: []querymodel.Order{
			{Expression: querymodel.Expression{Kind: "result", Alias: "created_at"}, Direction: "desc"},
			{Expression: querymodel.Expression{Kind: "field", Alias: "l", FieldKey: "id"}, Direction: "asc"},
		},
		Limit: 100,
	}
	statement, err := emitter.statementKeysetPage(plan, []string{`"source" AS (SELECT 1)`}, []any{"2026-08-30T00:00:00Z", "id-20"}, 20, 10)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToUpper(statement), " OFFSET ") {
		t.Fatalf("keyset statement contains OFFSET: %s", statement)
	}
	for _, required := range []string{`"__cursor_null_0" ASC`, `"__cursor_value_0" DESC`, `"__cursor_value_1" ASC`, `"__cursor_value_0" < ?`, `"__cursor_value_1" > ?`, "LIMIT 11"} {
		if !strings.Contains(statement, required) {
			t.Fatalf("keyset statement missing %q: %s", required, statement)
		}
	}
	if len(args) != 10 {
		t.Fatalf("keyset args=%#v", args)
	}
}

func TestReportObjectSQLKeysetPageHandlesNullOrderValue(t *testing.T) {
	args := []any{}
	emitter := objectQueryEmitter{dialect: objectSQLGoldenDialect{driver: "sqlite"}, profile: objectQueryTestEngineProfile("sqlite"), args: &args}
	plan := querymodel.Plan{
		Sources:     []querymodel.Source{{Alias: "l"}},
		Projections: []querymodel.Projection{{Alias: "value", Expression: querymodel.Expression{Kind: "field", Alias: "l", FieldKey: "value"}}},
		OrderBy: []querymodel.Order{
			{Expression: querymodel.Expression{Kind: "result", Alias: "value"}, Direction: "asc"},
			{Expression: querymodel.Expression{Kind: "field", Alias: "l", FieldKey: "id"}, Direction: "asc"},
		},
		Limit: 20,
	}
	statement, err := emitter.statementKeysetPage(plan, []string{`"source" AS (SELECT 1)`}, []any{nil, "id-2"}, 2, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(statement, `"__cursor_value_0" IS NULL`) || strings.Contains(statement, `"__cursor_value_0" >`) {
		t.Fatalf("NULL keyset predicate is not stable: %s", statement)
	}
}

func TestReportObjectSQLKeysetPageRanksGroupedValuesAfterAggregation(t *testing.T) {
	args := []any{}
	emitter := objectQueryEmitter{dialect: objectSQLGoldenDialect{driver: "mysql"}, profile: objectQueryTestEngineProfile("mysql"), args: &args}
	bucket := querymodel.Expression{
		Kind: "function", Name: "date_bucket", Value: "day", Type: "datetime",
		Arguments: []querymodel.Expression{{Kind: "field", Alias: "touch", FieldKey: "occurred_at", Type: "datetime"}},
	}
	plan := querymodel.Plan{
		Sources: []querymodel.Source{{Alias: "touch"}},
		Projections: []querymodel.Projection{
			{Alias: "day_bucket", Expression: bucket},
			{Alias: "activity_count", Expression: querymodel.Expression{Kind: "aggregate", Name: "count", Type: "integer", Arguments: []querymodel.Expression{{Kind: "field", Alias: "touch", FieldKey: "id", Type: "text"}}}},
		},
		GroupBy: []querymodel.Expression{bucket},
		OrderBy: []querymodel.Order{{Expression: querymodel.Expression{Kind: "result", Alias: "day_bucket"}, Direction: "asc"}},
		Limit:   100,
	}
	statement, err := emitter.statementKeysetPage(plan, []string{"`source` AS (SELECT 1)"}, nil, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	wantRank := "CASE WHEN `__cursor_value_0` IS NULL THEN 1 ELSE 0 END AS `__cursor_null_0`"
	if !strings.Contains(statement, "`domainry_query_base` AS (") || !strings.Contains(statement, "`domainry_query_page` AS (SELECT") || !strings.Contains(statement, wantRank) {
		t.Fatalf("grouped keyset statement does not rank the aggregated alias in an outer layer: %s", statement)
	}
	rankStart := strings.Index(statement, wantRank)
	if rankStart < 0 || strings.Contains(statement[rankStart:rankStart+len(wantRank)], "occurred_at") {
		t.Fatalf("cursor NULL rank still references the raw grouped field: %s", statement)
	}
}
