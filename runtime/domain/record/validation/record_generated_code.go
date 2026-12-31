package validation

import (
	"maps"
	"slices"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const GeneratedCodeReadOnly = "backend.validation.generated_code_read_only"

// Even null, an empty value or the current code represents a client write.
func RecordValidateGeneratedInput(object definitionmodel.ObjectSchema, input map[string]any) error {
	for _, field := range object.Fields {
		if _, supplied := input[field.Key]; supplied && field.GeneratedCode.Enabled() {
			return validationError(GeneratedCodeReadOnly, "field", field.Key)
		}
	}
	return nil
}

func RecordValidateGeneratedValues(expected map[string]string, data map[string]any) error {
	for _, key := range slices.Sorted(maps.Keys(expected)) {
		if data[key] != expected[key] {
			return validationError(GeneratedCodeReadOnly, "field", key)
		}
	}
	return nil
}
