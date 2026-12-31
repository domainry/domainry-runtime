package recordmodel

import (
	"slices"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// DictionaryKey is an installation-owned Metadata reference. Never infer
// membership from the display labels included in an application schema.
func DictionaryKey(field definitionmodel.FieldSchema) string {
	if field.Type != "select" && field.Type != RecordMultiSelectFieldType {
		return ""
	}
	key, _ := field.Config["dictionary_key"].(string)
	return key
}

func HasDictionary(object definitionmodel.ObjectSchema) bool {
	for _, field := range object.Fields {
		if DictionaryKey(field) != "" {
			return true
		}
	}
	return false
}

type DictionaryChoice struct {
	Code   string
	Label  string
	Labels map[string]string
	Order  int
	Active bool
}

func (c DictionaryChoice) Name(locale, fallback string) string {
	for _, tag := range RecordLocalizationLocales(locale, fallback) {
		if name := c.Labels[tag]; name != "" {
			return name
		}
	}
	if c.Label != "" {
		return c.Label
	}
	return c.Code
}

// RecordDictionary is a single published revision. Only the default entries
// decide membership and availability. Translations can only change labels.
type RecordDictionary struct {
	Choices []DictionaryChoice
	active  map[string]bool
}

func NewRecordDictionary(items []DictionaryChoice) RecordDictionary {
	d := RecordDictionary{Choices: slices.Clone(items), active: make(map[string]bool, len(items))}
	for _, choice := range items {
		d.active[choice.Code] = choice.Active
	}
	slices.SortFunc(d.Choices, func(a, b DictionaryChoice) int {
		if a.Order < b.Order {
			return -1
		}
		if a.Order > b.Order {
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	return d
}

func (d RecordDictionary) Allows(code string) bool { return d.active[code] }

// DictionaryCodes extracts the persisted representation, including arrays
// decoded from a serialized mutation plan.
func DictionaryCodes(f definitionmodel.FieldSchema, v any) ([]string, bool) {
	if v == nil {
		return nil, true
	}
	if f.Type == "select" {
		code, ok := v.(string)
		if code == "" {
			return nil, ok
		}
		return []string{code}, ok
	}
	normalized, err := RecordNormalizeStructuredFieldValue(f, v)
	if err != nil {
		return nil, false
	}
	if normalized == nil {
		return nil, true
	}
	codes, ok := normalized.([]string)
	return codes, ok
}
