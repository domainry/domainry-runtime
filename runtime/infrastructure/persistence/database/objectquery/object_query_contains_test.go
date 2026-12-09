package objectquery

import (
	"reflect"
	"strings"
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
)

func TestReportContainsUsesORMEscapingAndExistingParameterOffsets(t *testing.T) {
	expression := querymodel.Expression{Kind: "function", Name: "contains", Type: "boolean", Arguments: []querymodel.Expression{
		{Kind: "field", Alias: "v", FieldKey: "customer", Type: "text"}, {Kind: "parameter", Name: "keyword", Type: "text"},
	}}
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			dialect := objectSQLGoldenDialect{driver: driver}
			args := []any{"tenant-a", "store-a"}
			emitter := objectQueryEmitter{dialect: dialect, profile: objectQueryTestEngineProfile(driver), args: &args, parameters: map[string]any{"keyword": " 50%_off~猫 ' "}}
			sql, err := emitter.expression(expression)
			want := "(" + dialect.Identifier("v") + "." + dialect.Identifier("customer") + " LIKE " + dialect.Placeholder(3) + " ESCAPE '~')"
			if err != nil || sql != want || !reflect.DeepEqual(args, []any{"tenant-a", "store-a", "% 50~%~_off~~猫 ' %"}) {
				t.Fatalf("sql=%q args=%#v error=%v", sql, args, err)
			}
			emitter.parameters["keyword"] = nil
			if sql, err := emitter.expression(expression); err != nil || sql != "NULL" || len(args) != 3 {
				t.Fatalf("null sql=%q error=%v", sql, err)
			}
			emitter.parameters["keyword"] = 1
			if _, err := emitter.expression(expression); err == nil {
				t.Fatal("non-text value reached SQL")
			}
			delete(emitter.parameters, "keyword")
			if _, err := emitter.expression(expression); err == nil || !strings.Contains(err.Error(), "missing bound report parameter") {
				t.Fatalf("missing parameter: %v", err)
			}
		})
	}
	for _, arguments := range [][]querymodel.Expression{
		nil, expression.Arguments[:1],
		{{Kind: "literal", Type: "text"}, expression.Arguments[1]},
		{expression.Arguments[0], {Kind: "field", Type: "text"}},
		{{Kind: "field", Alias: "v", FieldKey: "amount", Type: "integer"}, expression.Arguments[1]},
	} {
		invalid := expression
		invalid.Arguments = arguments
		emitter := objectQueryEmitter{}
		if _, err := emitter.expression(invalid); err == nil {
			t.Fatalf("invalid bound expression accepted: %+v", invalid)
		}
	}
}

func TestReportContainsSupportsGovernedConcatAcrossDialects(t *testing.T) {
	expression := querymodel.Expression{Kind: "function", Name: "contains", Type: "boolean", Arguments: []querymodel.Expression{
		{Kind: "function", Name: "concat", Type: "text", Arguments: []querymodel.Expression{
			{Kind: "field", Alias: "e", FieldKey: "last_name", Type: "text"},
			{Kind: "parameter", Name: "space", Type: "text"},
			{Kind: "field", Alias: "e", FieldKey: "first_name", Type: "text"},
		}},
		{Kind: "parameter", Name: "keyword", Type: "text"},
	}}
	for _, driver := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(driver, func(t *testing.T) {
			dialect := objectSQLGoldenDialect{driver: driver}
			args := []any{"tenant-a", "store-a"}
			emitter := objectQueryEmitter{
				dialect: dialect, profile: objectQueryTestEngineProfile(driver), args: &args,
				parameters: map[string]any{"space": " ", "keyword": "山田%_太郎"},
			}
			left := dialect.Identifier("e") + "." + dialect.Identifier("last_name")
			right := dialect.Identifier("e") + "." + dialect.Identifier("first_name")
			joined := "(" + left + " || " + dialect.Placeholder(3) + " || " + right + ")"
			if driver == "mysql" {
				joined = "CONCAT(" + left + ", " + dialect.Placeholder(3) + ", " + right + ")"
			}
			got, err := emitter.expression(expression)
			want := "(" + joined + " LIKE " + dialect.Placeholder(4) + " ESCAPE '~')"
			if err != nil || got != want || !reflect.DeepEqual(args, []any{"tenant-a", "store-a", " ", "%山田~%~_太郎%"}) {
				t.Fatalf("sql=%q want=%q args=%#v error=%v", got, want, args, err)
			}
		})
	}
}
