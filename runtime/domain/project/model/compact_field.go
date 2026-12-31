package projectmodel

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// UnmarshalJSON accepts the source model's compact field declaration. The
// expanded Field value exists only inside Runtime after decoding.
func (field *Field) UnmarshalJSON(raw []byte) error {
	var declaration string
	if err := json.Unmarshal(raw, &declaration); err != nil {
		return fmt.Errorf("field declaration must be a compact string: %w", err)
	}
	parsed, err := parseFieldDeclaration(declaration)
	if err != nil {
		return err
	}
	*field = parsed
	return nil
}

func parseFieldDeclaration(declaration string) (Field, error) {
	parts := strings.Split(declaration, ";")
	head := parts[0]
	if head == "" || strings.TrimSpace(declaration) != declaration {
		return Field{}, fmt.Errorf("invalid compact field declaration %q", declaration)
	}
	defaultText, hasDefault := "", false
	if index := strings.IndexByte(head, '='); index >= 0 {
		defaultText, hasDefault = head[index+1:], true
		head = head[:index]
		if defaultText == "" {
			return Field{}, fmt.Errorf("field default must not be empty")
		}
	}
	result := Field{}
	if strings.HasPrefix(head, "relation") {
		rest := strings.TrimPrefix(head, "relation")
		if strings.HasPrefix(rest, "!") {
			result.Required = true
			rest = rest[1:]
		}
		if !strings.HasPrefix(rest, "->") || !stableKeyPattern.MatchString(rest[2:]) {
			return Field{}, fmt.Errorf("relation field requires one stable ->target")
		}
		result.Type = "relation"
		result.Relation = &Relation{TargetObjectKey: rest[2:]}
	} else if strings.HasPrefix(head, "select") || strings.HasPrefix(head, recordmodel.RecordMultiSelectFieldType) {
		result.Type = "select"
		if strings.HasPrefix(head, recordmodel.RecordMultiSelectFieldType) {
			result.Type = recordmodel.RecordMultiSelectFieldType
			if hasDefault {
				return Field{}, fmt.Errorf("multi_select does not accept scalar defaults")
			}
		}
		rest := strings.TrimPrefix(head, result.Type)
		if strings.HasPrefix(rest, "!") {
			result.Required = true
			rest = rest[1:]
		}
		if key, dynamic := strings.CutPrefix(rest, "@"); dynamic {
			if !stableKeyPattern.MatchString(key) || hasDefault {
				return Field{}, fmt.Errorf("dictionary options need a stable key and cannot have a fixed default")
			}
			result.DictionaryKey = key
		} else {
			if len(rest) < 3 || rest[0] != '[' || rest[len(rest)-1] != ']' {
				return Field{}, fmt.Errorf("%s field requires [value|value] options or @dictionary_key", result.Type)
			}
			result.Validation.Options = strings.Split(rest[1:len(rest)-1], "|")
			seen := map[string]bool{}
			for _, option := range result.Validation.Options {
				if !stableKeyPattern.MatchString(option) || seen[option] {
					return Field{}, fmt.Errorf("select options must be unique stable keys")
				}
				seen[option] = true
			}
		}
	} else {
		result.Type = strings.TrimSuffix(head, "!")
		result.Required = strings.HasSuffix(head, "!")
		if !stableKeyPattern.MatchString(result.Type) || result.Type == "relation" || result.Type == "select" {
			return Field{}, fmt.Errorf("invalid field type %q", head)
		}
	}
	if hasDefault {
		value, err := compactFieldDefault(result.Type, defaultText)
		if err != nil {
			return Field{}, err
		}
		result.Default = value
		if result.Type == "select" {
			found := false
			for _, option := range result.Validation.Options {
				if option == defaultText {
					found = true
				}
			}
			if !found {
				return Field{}, fmt.Errorf("select default %q is not an option", defaultText)
			}
		}
	}
	seenAttributes := map[string]bool{}
	for _, attribute := range parts[1:] {
		key, value, hasValue := strings.Cut(attribute, "=")
		if key == "" || seenAttributes[key] {
			return Field{}, fmt.Errorf("empty or duplicate field attribute %q", key)
		}
		seenAttributes[key] = true
		switch key {
		case "unique":
			if hasValue {
				return Field{}, fmt.Errorf("unique does not take a value")
			}
			result.Unique = true
		case "sensitive":
			if hasValue {
				return Field{}, fmt.Errorf("sensitive does not take a value")
			}
			result.Sensitive = true
		case "unit":
			if result.Type != "integer" || !hasValue || !stableKeyPattern.MatchString(value) {
				return Field{}, fmt.Errorf("unit requires an integer and a stable lowercase unit key")
			}
			result.Unit = value
		case "max_items":
			limit, err := strconv.Atoi(value)
			if result.Type != recordmodel.RecordMultiSelectFieldType || !hasValue || err != nil || limit < 1 || limit > recordmodel.RecordMultiSelectMaximumItems {
				return Field{}, fmt.Errorf("max_items requires a multi_select field and an integer between 1 and %d", recordmodel.RecordMultiSelectMaximumItems)
			}
			result.MaxItems = limit
		case "min_length", "max_length":
			number, err := strconv.Atoi(value)
			if !hasValue || err != nil || number <= 0 {
				return Field{}, fmt.Errorf("%s requires a positive integer", key)
			}
			if key == "min_length" {
				result.Validation.MinLength = number
			} else {
				result.Validation.MaxLength = number
			}
		case "min", "max", "exclusive_min", "exclusive_max":
			if seenAttributes["min"] && seenAttributes["exclusive_min"] || seenAttributes["max"] && seenAttributes["exclusive_max"] {
				return Field{}, fmt.Errorf("choose one inclusive or exclusive bound per endpoint")
			}
			number := json.Number(value)
			if _, err := json.Marshal(number); !hasValue || value == "" || err != nil {
				return Field{}, fmt.Errorf("%s requires a number", key)
			}
			if key == "min" || key == "exclusive_min" {
				result.Validation.MinExclusive = key == "exclusive_min"
				result.Validation.Min = number
			} else {
				result.Validation.MaxExclusive = key == "exclusive_max"
				result.Validation.Max = number
			}
		case "pattern":
			if !hasValue || value == "" {
				return Field{}, fmt.Errorf("pattern requires a value")
			}
			result.Validation.Pattern = value
		case "shape":
			if result.Type != "json" || !hasValue || (value != "object" && value != "array") {
				return Field{}, fmt.Errorf("shape requires a json field and object or array")
			}
			result.JSONShape = value
		case "lifecycle_erase":
			if !hasValue || (value != "retain" && value != "anonymize" && value != "delete") {
				return Field{}, fmt.Errorf("lifecycle_erase requires retain, anonymize, or delete")
			}
			result.LifecycleErase = value
		case "lifecycle_subject_identity", "lifecycle_subject_file", "lifecycle_subject_relation":
			if hasValue {
				return Field{}, fmt.Errorf("%s does not take a value", key)
			}
			switch key {
			case "lifecycle_subject_identity":
				result.LifecycleSubjectIdentity = true
			case "lifecycle_subject_file":
				result.LifecycleSubjectFile = true
			case "lifecycle_subject_relation":
				result.LifecycleSubjectRelation = true
			}
		default:
			return Field{}, fmt.Errorf("unsupported field attribute %q", key)
		}
	}
	if result.LifecycleSubjectFile && result.Type != "file" && result.Type != "file_list" {
		return Field{}, fmt.Errorf("lifecycle_subject_file requires file or file_list")
	}
	if result.LifecycleSubjectRelation && result.Type != "relation" {
		return Field{}, fmt.Errorf("lifecycle_subject_relation requires a relation")
	}
	return result, nil
}

func compactFieldDefault(fieldType, value string) (json.RawMessage, error) {
	switch fieldType {
	case "integer":
		if _, err := strconv.ParseInt(value, 10, 64); err != nil {
			return nil, fmt.Errorf("invalid integer default %q", value)
		}
		return json.RawMessage(value), nil
	case "percent":
		// Keep the original JSON number for the field-specific rounding policy.
		if len(value) == 0 || (value[0] != '-' && (value[0] < '0' || value[0] > '9')) || !json.Valid([]byte(value)) {
			return nil, fmt.Errorf("invalid percent default %q", value)
		}
		return json.RawMessage(value), nil
	case "number", "decimal":
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || !json.Valid([]byte(value)) {
			return nil, fmt.Errorf("invalid %s default %q", fieldType, value)
		}
		return json.RawMessage(value), nil
	case "boolean":
		if value != "true" && value != "false" {
			return nil, fmt.Errorf("invalid boolean default %q", value)
		}
		return json.RawMessage(value), nil
	default:
		encoded, err := json.Marshal(value)
		return encoded, err
	}
}
