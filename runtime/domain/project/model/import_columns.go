package projectmodel

import (
	"slices"
	"strings"
	"unicode"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func validateImportColumns(o Object, path string, add func(string, string, string)) {
	seen := make(map[string]bool, len(o.Fields)+len(o.ImportColumns))
	for key := range o.Fields {
		seen[recordmodel.NormalizeImportColumn(key)] = true
	}
	for label, key := range o.ImportColumns {
		location := path + "/import_columns/" + pointerToken(label)
		column := recordmodel.NormalizeImportColumn(label)
		switch {
		case column == "" || strings.TrimSpace(label) != label || strings.Contains(label, "@") || strings.HasSuffix(label, "__display") || strings.IndexFunc(label, unicode.IsControl) >= 0:
			add("project_model.import_column_invalid", location, "expected a nonempty column label without translation or display syntax")
		case seen[column]:
			add("project_model.import_column_ambiguous", location, "column conflicts with a field key or another import column")
		case o.Fields[key].Key == "" || o.runtimeOwnsField(key) || o.FieldPolicies[key].GeneratedCode != nil || o.LedgerPolicy != nil:
			add("project_model.import_column_invalid", location, "column must reference an importable business field")
		}
		seen[column] = true
	}
}

func (o Object) importAliases(field string) []string {
	var labels []string
	for label, key := range o.ImportColumns {
		if key == field {
			labels = append(labels, label)
		}
	}
	slices.Sort(labels)
	return labels
}
