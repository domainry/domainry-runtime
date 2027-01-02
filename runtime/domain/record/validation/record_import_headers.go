package validation

import (
	"fmt"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// ImportVocabulary adds project-declared translations to the model's own
// field and option aliases. Its zero value uses the model alone.
type ImportVocabulary struct {
	Labels func(key string) []string
}

func (v ImportVocabulary) FieldHeaderAliases(object definitionmodel.ObjectSchema) map[string]definitionmodel.FieldSchema {
	fieldByHeader := map[string]definitionmodel.FieldSchema{}
	for _, field := range object.Fields {
		for _, alias := range v.fieldHeaderAliasValues(object.Key, field) {
			if normalized := RecordNormalizeImportHeaderAlias(alias); normalized != "" {
				if previous, found := fieldByHeader[normalized]; found && previous.Key != field.Key {
					// A zero entry marks an ambiguous mapping. Never pick a winner
					// based on the iteration order of the field catalog.
					fieldByHeader[normalized] = definitionmodel.FieldSchema{}
				} else {
					fieldByHeader[normalized] = field
				}
			}
		}
		if strings.TrimSpace(field.Key) != "" && field.Key != RecordNormalizeImportHeaderAlias(field.Key) {
			fieldByHeader[strings.TrimSpace(field.Key)] = field
		}
	}
	return fieldByHeader
}

func (v ImportVocabulary) fieldHeaderAliasValues(objectKey string, field definitionmodel.FieldSchema) []string {
	aliases := []string{field.Key, field.Name}
	aliases = append(aliases, importStringListFromAny(field.Config["import_aliases"])...)
	if v.Labels != nil {
		fieldKey := strings.TrimSpace(field.Key)
		aliases = append(aliases, v.Labels("field."+strings.TrimSpace(objectKey)+"."+fieldKey)...)
		aliases = append(aliases, v.Labels("field."+fieldKey)...)
	}
	for _, record := range []map[string]any{field.Config, importMapValue(field.Config["ui"])} {
		for _, key := range []string{"label", "display_label", "name", "alias", "aliases"} {
			aliases = append(aliases, importStringListFromAny(record[key])...)
			if text := strings.TrimSpace(fmt.Sprint(record[key])); text != "" && text != "<nil>" {
				aliases = append(aliases, text)
			}
		}
	}
	return aliases
}

func RecordNormalizeImportHeaderAlias(value string) string {
	return recordmodel.NormalizeImportColumn(value)
}

func RecordImportErrorSummary(row recordmodel.RecordImportPreviewRow) string {
	if len(row.Issues) == 0 {
		if row.Duplicate {
			return "backend.import.duplicate_row"
		}
		return ""
	}
	parts := make([]string, 0, len(row.Issues))
	for _, issue := range row.Issues {
		code := strings.TrimSpace(issue.Code)
		if code == "" {
			code = strings.TrimSpace(issue.Message)
		}
		if issue.Field != "" {
			code = issue.Field + ":" + code
		}
		if code != "" {
			parts = append(parts, code)
		}
	}
	return strings.Join(parts, "; ")
}

func importMapValue(value any) map[string]any {
	record, _ := value.(map[string]any)
	return record
}
