package contract

import (
	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryengine "github.com/domainry/domainry-query-sdk/query"
	queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectqueryservice "github.com/domainry/domainry-runtime/runtime/domain/objectquery/service"
)

// CompileReportObjectSQL projects Runtime metadata into the neutral ObjectQuery
// compiler. Report is one consumer of the resulting plan, not its owner.
func CompileReportObjectSQL(schema querymodel.Schema, objects map[string]definitionmodel.ObjectSchema) (querymodel.Plan, error) {
	projected, err := ReportEngineObjects(objects)
	if err != nil {
		return querymodel.Plan{}, err
	}
	return queryobjectsql.Compile(schema, projected)
}

// CanonicalReportObjectSQL returns the publication contract derived by the
// neutral query compiler while keeping Runtime ObjectSchema behind this adapter.
func CanonicalReportObjectSQL(schema querymodel.Schema, objects map[string]definitionmodel.ObjectSchema) (querymodel.Schema, querymodel.Plan, error) {
	projected, err := ReportEngineObjects(objects)
	if err != nil {
		return querymodel.Schema{}, querymodel.Plan{}, err
	}
	return queryobjectsql.Canonical(schema, projected)
}

// ReportObjectSQLSourceObjects discovers SQL-owned source dependencies when a
// canonical or legacy source assertion is not present yet.
func ReportObjectSQLSourceObjects(schema querymodel.Schema) ([]string, error) {
	if len(schema.SourceObjects) > 0 {
		return append([]string(nil), schema.SourceObjects...), nil
	}
	return queryobjectsql.DiscoverSources(schema.SQL)
}

// ReportEngineObjects is the single Runtime-to-ObjectQuery metadata projection.
// Invalid decimal metadata fails closed for every Report path.
func ReportEngineObjects(objects map[string]definitionmodel.ObjectSchema) (map[string]queryengine.Object, error) {
	return objectqueryservice.ProjectObjects(objects)
}
