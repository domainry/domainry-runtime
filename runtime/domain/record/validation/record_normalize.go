package validation

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func RecordNormalizeData(object definitionmodel.ObjectSchema, data map[string]any, partial bool) (map[string]any, error) {
	if data == nil {
		data = map[string]any{}
	}
	fields := make(map[string]definitionmodel.FieldSchema, len(object.Fields))
	for _, field := range object.Fields {
		fields[field.Key] = field
	}
	out := map[string]any{}
	for key, value := range data {
		field, ok := fields[key]
		if !ok {
			return nil, validationError("backend.validation.unknown_field", "field", key, "object", object.Key)
		}
		// PATCH semantics distinguish an omitted key from an explicit null. The
		// latter clears an optional field and is required by relation set_null.
		if partial && value == nil {
			out[key] = nil
			continue
		}
		normalized, err := RecordNormalizeFieldValue(field, value)
		if err != nil {
			return nil, err
		}
		// Presence in the input is the PATCH intent. An explicit empty string
		// replaces the previous value, just as null clears it; neither is omission.
		out[key] = normalized
	}
	return out, nil
}

func RecordNormalizeFieldValue(field definitionmodel.FieldSchema, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch field.Type {
	case "text", "long_text":
		// Plain text has no implicit whitespace policy. Business normalization
		// (for example a display name or an identity match key) belongs to the
		// declared model/Handler and must not alter the original text value.
		text, ok := literalStringValue(value)
		if !ok {
			return nil, validationError("backend.validation.string", "field", field.Key)
		}
		return text, nil
	case "integer":
		number, ok := integerValue(value)
		if !ok {
			return nil, validationError("backend.validation.integer", "field", field.Key)
		}
		return number, nil
	case "currency", "percent":
		config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
		if err != nil {
			return nil, recordDecimalValidationError(err, field.Key)
		}
		number, err := recordmodel.RecordNormalizeDecimal(value, config)
		if err != nil {
			return nil, recordDecimalValidationError(err, field.Key)
		}
		return number, nil
	case "number":
		number, ok := numericValue(value)
		if !ok {
			return nil, validationError("backend.validation.number", "field", field.Key)
		}
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, validationError("backend.validation.finite_number", "field", field.Key)
		}
		return number, nil
	case "boolean":
		boolean, ok := boolValue(value)
		if !ok {
			return nil, validationError("backend.validation.boolean", "field", field.Key)
		}
		return boolean, nil
	case "date":
		text, ok := stringValue(value)
		if !ok {
			return nil, validationError("backend.validation.date_string", "field", field.Key)
		}
		if strings.TrimSpace(text) == "" {
			return "", nil
		}
		if _, err := time.Parse("2006-01-02", text); err != nil {
			return nil, validationError("backend.validation.date_format", "field", field.Key)
		}
		return text, nil
	case "datetime":
		text, ok := stringValue(value)
		if !ok {
			return nil, validationError("backend.validation.datetime_string", "field", field.Key)
		}
		if strings.TrimSpace(text) == "" {
			return "", nil
		}
		if _, err := time.Parse(time.RFC3339, text); err != nil {
			return nil, validationError("backend.validation.datetime_format", "field", field.Key)
		}
		return text, nil
	case recordmodel.RecordFileFieldType, recordmodel.RecordFileListFieldType:
		normalized, err := recordmodel.RecordNormalizeFileFieldValue(field, value)
		if err != nil {
			return nil, recordFileValidationError(err, field.Key)
		}
		return normalized, nil
	case recordmodel.RecordMultiSelectFieldType, recordmodel.RecordJSONFieldType:
		normalized, err := recordmodel.RecordNormalizeStructuredFieldValue(field, value)
		if err != nil {
			return nil, recordStructuredValidationError(err, field.Key)
		}
		return normalized, nil
	default:
		text, ok := stringValue(value)
		if !ok {
			return nil, validationError("backend.validation.string", "field", field.Key)
		}
		return text, nil
	}
}

func validateFieldType(field definitionmodel.FieldSchema, value any) error {
	if value == nil {
		return nil
	}
	switch field.Type {
	case "text", "long_text", "email", "phone", "url", "select", "user", "relation", "date", "datetime":
		if _, ok := value.(string); !ok {
			return validationError("backend.validation.string", "field", field.Key)
		}
	case "currency", "percent":
		config, err := recordmodel.RecordNormalizeDecimalConfig(field.Config)
		if err != nil {
			return recordDecimalValidationError(err, field.Key)
		}
		if _, err := recordmodel.RecordNormalizeDecimal(value, config); err != nil {
			return recordDecimalValidationError(err, field.Key)
		}
	case "integer":
		switch typed := value.(type) {
		case int, int64:
			return nil
		case float64:
			if math.IsNaN(typed) || math.IsInf(typed, 0) || math.Trunc(typed) != typed || typed < math.MinInt64 || typed > math.MaxInt64 {
				return validationError("backend.validation.integer", "field", field.Key)
			}
		default:
			return validationError("backend.validation.integer", "field", field.Key)
		}
	case "number":
		switch typed := value.(type) {
		case float64:
			if math.IsNaN(typed) || math.IsInf(typed, 0) {
				return validationError("backend.validation.finite_number", "field", field.Key)
			}
		case int, int64, float32:
			return nil
		default:
			return validationError("backend.validation.number", "field", field.Key)
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return validationError("backend.validation.boolean", "field", field.Key)
		}
	case recordmodel.RecordFileFieldType, recordmodel.RecordFileListFieldType:
		if _, err := recordmodel.RecordNormalizeFileFieldValue(field, value); err != nil {
			return recordFileValidationError(err, field.Key)
		}
	case recordmodel.RecordMultiSelectFieldType, recordmodel.RecordJSONFieldType:
		if _, err := recordmodel.RecordNormalizeStructuredFieldValue(field, value); err != nil {
			return recordStructuredValidationError(err, field.Key)
		}
	}
	return nil
}

func recordFileValidationError(err error, fieldKey string) error {
	if contract, ok := err.(*recordmodel.RecordFileContractError); ok {
		return validationError(contract.Code, "field", fieldKey, "detail", contract.Detail)
	}
	return validationError("backend.validation.file_reference", "field", fieldKey)
}

func recordDecimalValidationError(err error, fieldKey string) error {
	if decimalError, ok := err.(*recordmodel.RecordDecimalError); ok {
		return validationError(decimalError.Code, "field", fieldKey)
	}
	return validationError("backend.decimal.value_invalid", "field", fieldKey)
}

func recordStructuredValidationError(err error, fieldKey string) error {
	if contract, ok := err.(*recordmodel.RecordStructuredFieldError); ok {
		return validationError(contract.Code, "field", fieldKey, "detail", contract.Detail)
	}
	return validationError("backend.validation.structured_value", "field", fieldKey)
}

func validateFieldRules(field definitionmodel.FieldSchema, value any) error {
	if RecordIsEmptyValue(value) {
		return nil
	}
	if text, ok := value.(string); ok {
		// Length limits count characters (Unicode code points), the unit the
		// published JSON Schema maxLength and a utf8mb4 VARCHAR(n) column use;
		// counting bytes refused 101 CJK characters against max_length=300.
		length := utf8.RuneCountInString(text)
		if minLength := field.Validation.MinLength; minLength > 0 && length < minLength {
			return validationError("backend.validation.min_length", "field", field.Key, "min", strconv.Itoa(minLength))
		}
		if maxLength := field.Validation.MaxLength; maxLength > 0 && length > maxLength {
			return validationError("backend.validation.max_length", "field", field.Key, "max", strconv.Itoa(maxLength))
		}
		if pattern := field.Validation.Pattern; pattern != "" {
			matched, err := regexp.MatchString(pattern, text)
			if err != nil {
				return validationError("backend.validation.invalid_pattern", "field", field.Key)
			}
			if !matched {
				return validationError("backend.validation.invalid_format", "field", field.Key)
			}
		}
		if field.Type == "select" {
			options := selectFieldOptions(field)
			if len(options) > 0 && !containsOption(options, text) {
				return validationError("backend.validation.invalid_option", "field", field.Key, "options", strings.Join(options, ", "))
			}
		}
	}
	if field.Type == recordmodel.RecordMultiSelectFieldType {
		options := selectFieldOptions(field)
		if len(options) > 0 {
			values, ok := value.([]string)
			if !ok {
				return validationError("backend.validation.multi_select", "field", field.Key)
			}
			for _, item := range values {
				if !containsOption(options, item) {
					return validationError("backend.validation.invalid_option", "field", field.Key, "options", strings.Join(options, ", "))
				}
			}
		}
	}
	if field.Validation.Min != "" || field.Validation.Max != "" {
		return validateNumericBounds(field, value)
	}
	return nil
}

// Compare the value that will be persisted (including currency rounding).
// In particular, neither an int64 nor a monetary amount may pass through float64.
func validateNumericBounds(field definitionmodel.FieldSchema, value any) error {
	normalized, err := RecordNormalizeFieldValue(field, value)
	if err != nil {
		return err
	}
	bounds := recordmodel.NumericBounds{Min: field.Validation.Min, Max: field.Validation.Max, MinExclusive: field.Validation.MinExclusive, MaxExclusive: field.Validation.MaxExclusive}
	switch bounds.Check(fmt.Sprint(normalized)) {
	case nil:
		return nil
	case recordmodel.ErrBelowMinimum:
		if bounds.MinExclusive {
			return validationError("backend.validation.exclusive_min", "field", field.Key, "min", bounds.Min.String())
		}
		return validationError("backend.validation.numeric_min", "field", field.Key, "min", bounds.Min.String())
	case recordmodel.ErrAboveMaximum:
		if bounds.MaxExclusive {
			return validationError("backend.validation.exclusive_max", "field", field.Key, "max", bounds.Max.String())
		}
		return validationError("backend.validation.numeric_max", "field", field.Key, "max", bounds.Max.String())
	default:
		return validationError("backend.validation.number", "field", field.Key)
	}
}

func selectFieldOptions(field definitionmodel.FieldSchema) []string {
	// Display snapshots cannot reject a retained code or authorize a new one.
	if recordmodel.DictionaryKey(field) != "" {
		return nil
	}
	options := compactStrings(field.Validation.Options)
	if len(options) > 0 {
		return options
	}
	options = dictionaryItemOptionKeys(field.Options)
	if len(options) > 0 {
		return options
	}
	for _, key := range []string{"options", "value_domain_items", "valueDomainItems"} {
		options = dictionaryItemOptionKeys(field.Config[key])
		if len(options) > 0 {
			return options
		}
	}
	if valueDomain, ok := field.Config["value_domain"].(map[string]any); ok {
		options = dictionaryItemOptionKeys(valueDomain["items"])
		if len(options) > 0 {
			return options
		}
	}
	if valueDomain, ok := field.Config["valueDomain"].(map[string]any); ok {
		options = dictionaryItemOptionKeys(valueDomain["items"])
		if len(options) > 0 {
			return options
		}
	}
	return stringListConfig(field.Config, "options")
}

func dictionaryItemOptionKeys(value any) []string {
	switch typed := value.(type) {
	case []appschemamodel.DictionaryItemSchema:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if option := dictionaryItemOptionKey(item.Key, item.Value); option != "" {
				out = append(out, option)
			}
		}
		return out
	case []map[string]any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if option := dictionaryMapItemOptionKey(item); option != "" {
				out = append(out, option)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			switch next := item.(type) {
			case appschemamodel.DictionaryItemSchema:
				if option := dictionaryItemOptionKey(next.Key, next.Value); option != "" {
					out = append(out, option)
				}
			case map[string]any:
				if option := dictionaryMapItemOptionKey(next); option != "" {
					out = append(out, option)
				}
			case string:
				if option := strings.TrimSpace(next); option != "" {
					out = append(out, option)
				}
			}
		}
		return out
	default:
		return nil
	}
}

func dictionaryMapItemOptionKey(item map[string]any) string {
	key := strings.TrimSpace(fmt.Sprint(item["key"]))
	value := strings.TrimSpace(fmt.Sprint(item["value"]))
	return dictionaryItemOptionKey(key, value)
}

func dictionaryItemOptionKey(key string, value string) string {
	if strings.TrimSpace(value) != "" && strings.TrimSpace(value) != "<nil>" {
		return strings.TrimSpace(value)
	}
	if strings.TrimSpace(key) != "" && strings.TrimSpace(key) != "<nil>" {
		return strings.TrimSpace(key)
	}
	return ""
}

func compactStrings(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if text := strings.TrimSpace(value); text != "" {
			out = append(out, text)
		}
	}
	return out
}

func stringConfig(config map[string]any, key string) (string, bool) {
	value, ok := config[key].(string)
	return value, ok && strings.TrimSpace(value) != ""
}

func stringListConfig(config map[string]any, key string) []string {
	raw, ok := config[key].([]any)
	if !ok {
		if typed, ok := config[key].([]string); ok {
			return typed
		}
		return nil
	}
	values := make([]string, 0, len(raw))
	for _, value := range raw {
		values = append(values, fmt.Sprint(value))
	}
	return values
}
