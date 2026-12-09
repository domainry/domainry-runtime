package service

import (
	"strings"

	queryengine "github.com/domainry/domainry-query-sdk/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

// ProjectObjects is the single Runtime ObjectSchema to neutral ObjectQuery
// metadata boundary. Disabled fields never enter a compiled plan.
func ProjectObjects(objects map[string]definitionmodel.ObjectSchema) (map[string]queryengine.Object, error) {
	projected := make(map[string]queryengine.Object, len(objects))
	for alias, object := range objects {
		fields := make([]queryengine.Field, 0, len(object.Fields))
		for _, field := range object.Fields {
			if strings.TrimSpace(field.DisabledAt) != "" {
				continue
			}
			metadata := queryengine.Field{Key: field.Key, Type: field.Type, Scale: -1, Unique: field.Unique}
			if strings.TrimSpace(field.Type) == "relation" {
				metadata.RelationTarget = recordvalidation.RecordRelationTarget(field)
				metadata.RelationCardinality = recordvalidation.RecordConfigString(field.Config["cardinality"])
				if metadata.RelationCardinality == "" {
					metadata.RelationCardinality = "many_to_one"
				}
			}
			switch strings.TrimSpace(field.Type) {
			case "currency", "decimal", "percent":
				config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
				if err != nil {
					return nil, err
				}
				metadata.Precision, metadata.Scale = config.Precision, config.Scale
			}
			fields = append(fields, metadata)
		}
		projected[alias] = queryengine.Object{Key: object.Key, Fields: fields}
	}
	return projected, nil
}
