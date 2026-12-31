package projectmodel

import definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"

// Module references (e.g. Identity) are checked by the owning module and
// must never be interpreted as local business tables.
func attachProjectRelations(objects []definitionmodel.ObjectSchema) {
	byKey := make(map[string]*definitionmodel.ObjectSchema, len(objects))
	for i := range objects {
		byKey[objects[i].Key] = &objects[i]
	}
	for i := range objects {
		source := &objects[i]
		for _, field := range source.Fields {
			target := byKey[field.Validation.Target]
			if field.Type != "relation" || target == nil {
				continue
			}
			edge := definitionmodel.ProjectRelation{Source: source.Key, Field: field.Key, Target: target.Key}
			source.ProjectRelations = append(source.ProjectRelations, edge)
			if source != target {
				target.ProjectRelations = append(target.ProjectRelations, edge)
			}
		}
	}
}
