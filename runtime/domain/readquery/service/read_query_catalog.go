package service

import (
	"fmt"
	"strings"
	"time"

	querymodel "github.com/domainry/domainry-query-sdk/model"
	queryobjectsql "github.com/domainry/domainry-query-sdk/query/objectsql"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	objectqueryservice "github.com/domainry/domainry-runtime/runtime/domain/objectquery/service"
	readquerymodel "github.com/domainry/domainry-runtime/runtime/domain/readquery/model"
)

var readQueryReservedParameters = map[string]querymodel.Parameter{
	"__subject_user_id":         {Key: "__subject_user_id", Type: "text"},
	"__subject_role_key":        {Key: "__subject_role_key", Type: "text"},
	"__subject_organization_id": {Key: "__subject_organization_id", Type: "text"},
}

type Catalog struct {
	definitions map[string]readquerymodel.Definition
}

func CompileCatalog(sources []readquerymodel.SourceDefinition, objects []definitionmodel.ObjectSchema) (*Catalog, error) {
	byKey := make(map[string]definitionmodel.ObjectSchema, len(objects))
	for _, object := range objects {
		byKey[strings.TrimSpace(object.Key)] = object
	}
	definitions := make(map[string]readquerymodel.Definition, len(sources))
	for _, source := range sources {
		key := strings.TrimSpace(source.Key)
		if key == "" || definitions[key].Key != "" {
			return nil, fmt.Errorf("read query key %q is empty or duplicated", key)
		}
		schema, err := readQuerySchema(source.Query)
		if err != nil {
			return nil, fmt.Errorf("compile read query %s: %w", key, err)
		}
		objectKeys, err := queryobjectsql.DiscoverSources(schema.SQL)
		if err != nil {
			return nil, fmt.Errorf("compile read query %s: %w", key, err)
		}
		compileObjects := make(map[string]definitionmodel.ObjectSchema, len(objectKeys))
		for _, objectKey := range objectKeys {
			object, exists := byKey[objectKey]
			if !exists {
				return nil, fmt.Errorf("compile read query %s: object %s is not installed", key, objectKey)
			}
			compileObjects[objectKey] = object
		}
		portable, err := objectqueryservice.ProjectObjects(compileObjects)
		if err != nil {
			return nil, fmt.Errorf("compile read query %s metadata: %w", key, err)
		}
		plan, err := queryobjectsql.Compile(schema, portable)
		if err != nil {
			return nil, fmt.Errorf("compile read query %s: %w", key, err)
		}
		aliasObjects := make(map[string]definitionmodel.ObjectSchema, len(plan.Sources))
		for _, planSource := range plan.Sources {
			aliasObjects[planSource.Alias] = compileObjects[planSource.ObjectKey]
		}
		timeout := time.Duration(schema.TimeoutMilliseconds) * time.Millisecond
		if timeout <= 0 {
			timeout = 5 * time.Second
		}
		definitions[key] = readquerymodel.Definition{Key: key, Query: schema, Plan: plan, Objects: aliasObjects, Timeout: timeout}
	}
	return &Catalog{definitions: definitions}, nil
}

func readQuerySchema(schema querymodel.Schema) (querymodel.Schema, error) {
	declared := make(map[string]querymodel.Parameter, len(schema.Parameters))
	for _, parameter := range schema.Parameters {
		key := strings.TrimSpace(parameter.Key)
		if reserved, ok := readQueryReservedParameters[key]; ok {
			if strings.TrimSpace(parameter.Type) != reserved.Type || parameter.List || parameter.Required || parameter.Default != nil {
				return querymodel.Schema{}, fmt.Errorf("reserved parameter %s has a fixed text contract", key)
			}
		}
		declared[key] = parameter
	}
	for key, parameter := range readQueryReservedParameters {
		if strings.Contains(schema.SQL, ":"+key) {
			if _, exists := declared[key]; !exists {
				schema.Parameters = append(schema.Parameters, parameter)
			}
		}
	}
	return schema, nil
}

func (c *Catalog) Definition(key string) (readquerymodel.Definition, bool) {
	if c == nil {
		return readquerymodel.Definition{}, false
	}
	definition, ok := c.definitions[strings.TrimSpace(key)]
	return definition, ok
}
