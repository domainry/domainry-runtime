package validation

import (
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// RecordNormalizeTranslations applies text validation to every override. The
// empty value removes the override even for a required base field.
func RecordNormalizeTranslations(object definitionmodel.ObjectSchema, input recordmodel.RecordTranslations) ([]recordmodel.RecordLocalizedValueMutation, error) {
	if len(input) == 0 {
		return nil, nil
	}
	values, err := recordmodel.RecordNormalizeTranslations(object, input)
	if err != nil {
		return nil, err
	}
	for _, value := range values {
		if value.TextValue == "" {
			continue
		}
		field, ok := findFieldSchema(object, value.FieldKey)
		if !ok {
			return nil, validationError("backend.record.localized_values_invalid", "field", value.FieldKey)
		}
		if err := validateFieldRules(field, value.TextValue); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// ValidateLocalizedMutations checks plans from internal writers before a
// transaction applies them. A plan must already contain canonical values.
func ValidateLocalizedMutations(object definitionmodel.ObjectSchema, operation string, values []recordmodel.RecordLocalizedValueMutation) error {
	if len(values) == 0 {
		return nil
	}
	if operation != "create" && operation != "update" {
		return validationError("backend.record.localized_values_invalid", "operation", operation)
	}
	seen := make(map[[2]string]bool, len(values))
	for _, value := range values {
		key := [2]string{value.FieldKey, value.Locale}
		field, ok := findFieldSchema(object, value.FieldKey)
		locale, err := recordmodel.RecordContentLocale(value.Locale)
		if seen[key] || err != nil || locale != value.Locale || !ok || field.Key != value.FieldKey || !recordmodel.RecordFieldIsLocalized(field) || strings.TrimSpace(value.TextValue) != value.TextValue {
			return validationError("backend.record.localized_values_invalid", "field", value.FieldKey)
		}
		if err := recordmodel.RecordValidateLocalizedField(field); err != nil {
			return err
		}
		if value.TextValue != "" {
			if err := validateFieldRules(field, value.TextValue); err != nil {
				return err
			}
		}
		seen[key] = true
	}
	return nil
}

// AddImportTranslation accepts only canonical project field keys. Human label
// aliases belong to the base columns and cannot select a translated field.
func AddImportTranslation(row *recordmodel.RecordImportPreviewRow, fields map[string]definitionmodel.FieldSchema, key, rawLocale, value string) error {
	field, ok := fields[key]
	locale, err := recordmodel.RecordContentLocale(rawLocale)
	if !ok || key != field.Key || !recordmodel.RecordFieldIsLocalized(field) || err != nil {
		return validationError("backend.record.localized_values_invalid", "field", key)
	}
	if row.Translations == nil {
		row.Translations = recordmodel.RecordTranslations{}
	}
	if row.Translations[locale] == nil {
		row.Translations[locale] = map[string]string{}
	}
	if _, found := row.Translations[locale][key]; found {
		return validationError("backend.import.duplicate_translation", "field", key)
	}
	row.Translations[locale][key] = value
	return nil
}
