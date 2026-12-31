package record

import (
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

type recordInputPreparation func(objectKey string, fields map[string]any, creating bool) error

// Recheck raw values after automation, before conversion. A derived candidate
// never receives create-only defaults a second time.
func (prepare recordInputPreparation) normalizeCandidate(object definitionmodel.ObjectSchema, fields map[string]any) (map[string]any, error) {
	if prepare != nil {
		if err := prepare(object.Key, fields, false); err != nil {
			return nil, err
		}
	}
	return recordvalidation.RecordNormalizeData(object, fields, false)
}
