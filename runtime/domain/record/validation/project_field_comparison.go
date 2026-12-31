package validation

import (
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// A comparison is resolved against the effective field schemas. The same
// resolver runs at project check and when evaluating a complete candidate.
type fieldComparison struct {
	left, right definitionmodel.FieldSchema
	rule        definitionmodel.CompareFields
}

func CheckFieldComparison(object definitionmodel.ObjectSchema, rule definitionmodel.CompareFields) error {
	_, err := resolveFieldComparison(object, rule)
	return err
}

func resolveFieldComparison(object definitionmodel.ObjectSchema, rule definitionmodel.CompareFields) (fieldComparison, error) {
	left, lok := findFieldSchema(object, rule.Left)
	right, rok := findFieldSchema(object, rule.Right)
	if !lok || !rok || rule.Left == rule.Right {
		return fieldComparison{}, fmt.Errorf("left and right must reference distinct fields on %s", object.Key)
	}
	switch rule.Missing {
	case "":
		if !left.Required || !right.Required {
			return fieldComparison{}, fmt.Errorf("choose require_both or skip_missing for optional operands")
		}
	case definitionmodel.CompareRequireBoth, definitionmodel.CompareSkipMissing:
	default:
		return fieldComparison{}, fmt.Errorf("unsupported missing operand policy %q", rule.Missing)
	}
	switch rule.Operator {
	case definitionmodel.CompareLT, definitionmodel.CompareLTE, definitionmodel.CompareGT, definitionmodel.CompareGTE, definitionmodel.CompareEQ, definitionmodel.CompareNE:
	default:
		return fieldComparison{}, fmt.Errorf("unsupported comparison operator %q", rule.Operator)
	}
	compatible := false
	switch left.Type {
	case "integer", "number":
		compatible = right.Type == "integer" || right.Type == "number"
	case "percent", "date", "datetime":
		compatible = right.Type == left.Type
	case "currency":
		a, err := recordmodel.RecordNormalizeDecimalConfig(left.Config)
		if err != nil {
			return fieldComparison{}, err
		}
		b, err := recordmodel.RecordNormalizeDecimalConfig(right.Config)
		if err != nil {
			return fieldComparison{}, err
		}
		if right.Type != "currency" || a.CurrencyCode != b.CurrencyCode || a.CurrencyCode == recordmodel.RecordDecimalDefaultCurrencyCode {
			return fieldComparison{}, fmt.Errorf("comparison requires two amounts with the same explicit currency_code")
		}
		compatible = true
	case "text", "long_text":
		compatible = (right.Type == "text" || right.Type == "long_text") && rule.Operator == definitionmodel.CompareNE
	}
	if !compatible {
		return fieldComparison{}, fmt.Errorf("cannot compare %s %s %s", left.Type, rule.Operator, right.Type)
	}
	return fieldComparison{left: left, right: right, rule: rule}, nil
}

func validateFieldComparison(object definitionmodel.ObjectSchema, rule definitionmodel.CompareFields, data map[string]any) error {
	comparison, err := resolveFieldComparison(object, rule)
	if err != nil {
		return stateMachineError(apperror.KindBadRequest, "backend.policy.comparison_invalid", "policy", rule.Key)
	}
	for _, key := range []string{rule.Left, rule.Right} {
		if RecordIsEmptyValue(data[key]) {
			if rule.Missing == definitionmodel.CompareSkipMissing {
				return nil
			}
			return stateMachineError(apperror.KindBadRequest, "backend.policy.comparison_required", "policy", rule.Key, "field", key)
		}
	}
	order, err := comparison.order(data)
	if err != nil {
		return err
	}
	if !comparison.accepts(order) {
		return stateMachineError(apperror.KindBadRequest, "backend.policy.compare_fields", "policy", rule.Key, "field", rule.Left, "other_field", rule.Right, "operator", string(rule.Operator))
	}
	return nil
}

func (c fieldComparison) order(data map[string]any) (int, error) {
	left, err := RecordNormalizeFieldValue(c.left, data[c.left.Key])
	if err != nil {
		return 0, err
	}
	right, err := RecordNormalizeFieldValue(c.right, data[c.right.Key])
	if err != nil {
		return 0, err
	}
	switch c.left.Type {
	case "text", "long_text", "date":
		// Normalization has validated dates as fixed-width YYYY-MM-DD strings.
		return strings.Compare(left.(string), right.(string)), nil
	case "datetime":
		a, err := comparisonInstant(c.left.Key, left.(string))
		if err != nil {
			return 0, err
		}
		b, err := comparisonInstant(c.right.Key, right.(string))
		if err != nil {
			return 0, err
		}
		return a.Compare(b), nil
	default:
		order, err := recordmodel.CompareNormalizedNumbers(fmt.Sprint(left), fmt.Sprint(right))
		if err != nil {
			return 0, validationError("backend.validation.number", "field", c.left.Key)
		}
		return order, nil
	}
}

func comparisonInstant(key, value string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, value)
	// Persistence stores milliseconds. Reject finer instants rather than let
	// a strict ordering become equality when the record is read back.
	if err != nil || t.Nanosecond()%int(time.Millisecond) != 0 {
		return time.Time{}, validationError("backend.validation.datetime_format", "field", key, "precision", "milliseconds")
	}
	return t, nil
}

func (c fieldComparison) accepts(order int) bool {
	switch c.rule.Operator {
	case definitionmodel.CompareLT:
		return order < 0
	case definitionmodel.CompareLTE:
		return order <= 0
	case definitionmodel.CompareGT:
		return order > 0
	case definitionmodel.CompareGTE:
		return order >= 0
	case definitionmodel.CompareEQ:
		return order == 0
	case definitionmodel.CompareNE:
		return order != 0
	default:
		return false
	}
}
