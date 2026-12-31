package recordmodel

import (
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/text/language"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

type RecordTranslations map[string]map[string]string

var recordLocalePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`)

// RecordContentLocale canonicalizes a language tag without applying UI aliases.
// Business content can distinguish en-GB from en-US.
func RecordContentLocale(value string) (string, error) {
	raw := strings.ReplaceAll(strings.TrimSpace(value), "_", "-")
	if len(raw) > 63 || !recordLocalePattern.MatchString(raw) {
		return "", fmt.Errorf("invalid record locale")
	}
	tag, err := language.Parse(raw)
	if err != nil || tag == language.Und || len(tag.String()) > 63 {
		return "", fmt.Errorf("invalid record locale")
	}
	return tag.String(), nil
}

func (q *RecordListQuery) NormalizeContentLocales() error {
	for _, dest := range []*string{&q.Locale, &q.FallbackLocale} {
		if *dest == "" {
			continue
		}
		locale, err := RecordContentLocale(*dest)
		if err != nil {
			return err
		}
		*dest = locale
	}
	return nil
}

func RecordFieldIsLocalized(field definitionmodel.FieldSchema) bool {
	if field.Config == nil {
		return false
	}
	switch value := field.Config["localized"].(type) {
	case bool:
		return value
	case string:
		return strings.EqualFold(strings.TrimSpace(value), "true")
	default:
		return false
	}
}

func RecordLocalizedFieldKeys(object definitionmodel.ObjectSchema) []string {
	fields := []string{}
	for _, field := range object.Fields {
		if RecordFieldIsLocalized(field) {
			fields = append(fields, strings.TrimSpace(field.Key))
		}
	}
	sort.Strings(fields)
	return fields
}

func RecordValidateLocalizedField(field definitionmodel.FieldSchema) error {
	switch strings.TrimSpace(field.Type) {
	case "text", "long_text":
	default:
		return fmt.Errorf("localized field %q must use text or long_text, got %q", field.Key, field.Type)
	}
	if field.Unique {
		return fmt.Errorf("localized field %q cannot be unique because uniqueness belongs to stable business values", field.Key)
	}
	return nil
}

func RecordValidateLocalizedFieldContract(object definitionmodel.ObjectSchema) error {
	for _, field := range object.Fields {
		if RecordFieldIsLocalized(field) {
			if err := RecordValidateLocalizedField(field); err != nil {
				return err
			}
		}
	}
	return nil
}

func RecordNormalizeTranslations(object definitionmodel.ObjectSchema, input RecordTranslations) ([]RecordLocalizedValueMutation, error) {
	if err := RecordValidateLocalizedFieldContract(object); err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, field := range RecordLocalizedFieldKeys(object) {
		allowed[field] = true
	}
	mutations := []RecordLocalizedValueMutation{}
	locales := map[string]bool{}
	for rawLocale, values := range input {
		locale, err := RecordContentLocale(rawLocale)
		if err != nil {
			return nil, err
		}
		if locales[locale] || len(values) == 0 {
			return nil, fmt.Errorf("duplicate or empty translation locale %q", locale)
		}
		locales[locale] = true
		for rawField, text := range values {
			field := strings.TrimSpace(rawField)
			if !allowed[field] || field != rawField {
				return nil, fmt.Errorf("invalid translation field %q on object %q", rawField, object.Key)
			}
			mutations = append(mutations, RecordLocalizedValueMutation{FieldKey: field, Locale: locale, TextValue: strings.TrimSpace(text)})
		}
	}
	sort.Slice(mutations, func(i, j int) bool {
		if mutations[i].Locale != mutations[j].Locale {
			return mutations[i].Locale < mutations[j].Locale
		}
		return mutations[i].FieldKey < mutations[j].FieldKey
	})
	return mutations, nil
}

func RecordLocalizationLocales(requested, fallback string) []string {
	locales := []string{}
	seen := map[string]bool{}
	for _, locale := range []string{requested, fallback} {
		locale = strings.ReplaceAll(strings.TrimSpace(locale), "_", "-")
		if locale != "" && !seen[locale] {
			seen[locale] = true
			locales = append(locales, locale)
		}
	}
	return locales
}

// WithDisplayLocale keeps row and field authorization tied to the base facts.
// A translated title must never alter ownership or satisfy a policy predicate.
func (r Record) WithDisplayLocale(requested, fallback string, fields []string, lookup func(field, locale string) (string, bool)) Record {
	result := &RecordLocalizationResolution{RequestedLocale: requested, FallbackLocale: fallback, FieldSources: make(map[string]string, len(fields)), base: r.Data}
	r.Data = maps.Clone(r.Data)
	if r.Data == nil {
		r.Data = map[string]any{}
	}
	locales := RecordLocalizationLocales(requested, fallback)
	for _, field := range fields {
		result.FieldSources[field] = "base"
		for _, locale := range locales {
			if value, ok := lookup(field, locale); ok {
				r.Data[field] = value
				result.FieldSources[field] = locale
				break
			}
		}
	}
	r.Localization = result
	return r
}

func (r Record) PolicyRecord() Record {
	if r.Localization != nil && r.Localization.base != nil {
		r.Data = r.Localization.base
	}
	r.Localization = nil
	return r
}

// ProjectLocalization also hides translation availability for masked fields.
func (r Record) ProjectLocalization(visible func(string) bool) Record {
	if r.Localization == nil {
		return r
	}
	projection := &RecordLocalizationResolution{RequestedLocale: r.Localization.RequestedLocale, FallbackLocale: r.Localization.FallbackLocale, FieldSources: map[string]string{}}
	for field, source := range r.Localization.FieldSources {
		if visible(field) {
			projection.FieldSources[field] = source
		}
	}
	r.Localization = nil
	if len(projection.FieldSources) > 0 {
		r.Localization = projection
	}
	return r
}
