package projectmodel

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// Validate declarations before exposing the object to the storage and write paths.
func (v FieldValidation) validateFor(kind string) error {
	if v.MinLength != 0 || v.MaxLength != 0 || v.Pattern != "" {
		switch kind {
		case "text", "long_text", "email", "phone", "url", "select":
		default:
			return fmt.Errorf("text constraints cannot be applied to %s", kind)
		}
		if v.MinLength < 0 || v.MaxLength < 0 || (v.MaxLength > 0 && v.MinLength > v.MaxLength) {
			return fmt.Errorf("invalid min_length/max_length range")
		}
		if v.Pattern != "" {
			if _, err := regexp.Compile(v.Pattern); err != nil {
				return fmt.Errorf("invalid pattern: %w", err)
			}
		}
	}
	if v.Min == "" && v.Max == "" {
		return nil
	}
	switch kind {
	case "number", "integer", "currency", "percent", "decimal":
	default:
		return fmt.Errorf("numeric constraints cannot be applied to %s", kind)
	}
	return v.bounds().Validate()
}

func (v FieldValidation) bounds() recordmodel.NumericBounds {
	return recordmodel.NumericBounds{Min: v.Min, Max: v.Max, MinExclusive: v.MinExclusive, MaxExclusive: v.MaxExclusive}
}

// Check the default with the exact scale and rounding used for a write.
func (field Field) validateNumericStorage(config recordmodel.RecordDecimalConfig) (string, error) {
	bounds := field.Validation.bounds()
	if err := bounds.ValidateStorage(field.Type, config); err != nil {
		return "", err
	}
	if len(field.Default) == 0 {
		return "", nil
	}
	var raw json.Number
	if err := json.Unmarshal(field.Default, &raw); err != nil || raw == "" {
		return "", fmt.Errorf("invalid numeric default")
	}
	value := raw.String()
	switch field.Type {
	case "percent", "currency":
		normalized, err := recordmodel.RecordNormalizeDecimal(raw, config)
		if err != nil {
			return "", fmt.Errorf("numeric default: %w", err)
		}
		value = normalized
	case "number":
		number, err := raw.Float64()
		if err != nil {
			return "", fmt.Errorf("numeric default: %w", err)
		}
		value = strconv.FormatFloat(number, 'g', -1, 64)
	}
	if err := bounds.Check(value); err != nil {
		return "", fmt.Errorf("numeric default violates field constraints: %w", err)
	}
	return value, nil
}
