package service

import (
	"testing"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	readquerymodel "github.com/domainry/domainry-runtime/runtime/domain/readquery/model"
)

func TestCompileCatalogInjectsReservedIdentityParametersAndFailsFast(t *testing.T) {
	objects := []definitionmodel.ObjectSchema{{Key: "task", Fields: []definitionmodel.FieldSchema{{Key: "assignee_id", Type: "user"}, {Key: "status", Type: "text"}}}}
	catalog, err := CompileCatalog([]readquerymodel.SourceDefinition{{Key: "my_tasks", Query: querymodel.Schema{
		SQL:        `SELECT t.record_id AS task_id FROM task t WHERE t.assignee_id = :__subject_user_id AND t.status IN (:statuses) LIMIT 20`,
		Parameters: []querymodel.Parameter{{Key: "statuses", Type: "text", List: true, Required: true}},
	}}}, objects)
	if err != nil {
		t.Fatal(err)
	}
	definition, found := catalog.Definition("my_tasks")
	if !found || definition.Plan.Parameters["__subject_user_id"].Type != "text" || !definition.Plan.Parameters["statuses"].List {
		t.Fatalf("definition=%#v found=%v", definition, found)
	}
	if _, err := CompileCatalog([]readquerymodel.SourceDefinition{{Key: "broken", Query: querymodel.Schema{SQL: `SELECT x.record_id AS id FROM missing x LIMIT 1`}}}, objects); err == nil {
		t.Fatal("unknown source did not fail startup compilation")
	}
	if _, err := CompileCatalog([]readquerymodel.SourceDefinition{{Key: "broken_reserved", Query: querymodel.Schema{
		SQL:        `SELECT t.record_id AS id FROM task t WHERE t.assignee_id = :__subject_user_id LIMIT 1`,
		Parameters: []querymodel.Parameter{{Key: "__subject_user_id", Type: "integer"}},
	}}}, objects); err == nil {
		t.Fatal("invalid reserved identity declaration was accepted")
	}
}
