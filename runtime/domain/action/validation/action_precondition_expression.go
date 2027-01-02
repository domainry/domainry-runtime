package validation

import (
	"fmt"
	"regexp"
	"strings"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

var actionPreconditionFieldPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)

// ActionPreconditionExpression is the normalized executable grammar shared by
// Action validation and conservative consumers of formally declared
// preconditions. Operands preserve Runtime comparison semantics: membership
// values are comma-separated literals, while comparison operators expose one
// right-hand operand.
type ActionPreconditionExpression struct {
	Field    string
	Operator string
	Operands []string
}

// ComparisonField identifies a second field only for ordered comparisons.
// Equality and membership always take literals, even when a literal happens
// to be the name of another field.
func (e ActionPreconditionExpression) ComparisonField() string {
	if len(e.Operands) != 1 {
		return ""
	}
	switch e.Operator {
	case ">", ">=", "<", "<=":
		right := e.Operands[0]
		if right != "today" && actionPreconditionFieldPattern.MatchString(right) {
			return right
		}
	}
	return ""
}

// ActionParsePreconditionExpression parses the exact precondition grammar the
// Runtime validates. Callers must still restrict which operators they can
// safely interpret; parsing an expression does not broaden its semantics.
func ActionParsePreconditionExpression(value string) (ActionPreconditionExpression, error) {
	text := strings.TrimSpace(strings.ToLower(value))
	if text == "" {
		return ActionPreconditionExpression{}, fmt.Errorf("precondition is empty")
	}
	if strings.HasSuffix(text, " is present") {
		field := strings.TrimSpace(strings.TrimSuffix(text, " is present"))
		if err := actionValidatePreconditionField(field); err != nil {
			return ActionPreconditionExpression{}, err
		}
		return ActionPreconditionExpression{Field: field, Operator: "is present"}, nil
	}
	for _, operator := range []string{" not in ", " in "} {
		if !strings.Contains(text, operator) {
			continue
		}
		parts := strings.SplitN(text, operator, 2)
		field := strings.TrimSpace(parts[0])
		if err := actionValidatePreconditionField(field); err != nil {
			return ActionPreconditionExpression{}, err
		}
		operands := []string{}
		for _, item := range strings.Split(parts[1], ",") {
			value, err := preconditionOperand(item)
			if err != nil {
				return ActionPreconditionExpression{}, err
			}
			operands = append(operands, value)
		}
		return ActionPreconditionExpression{Field: field, Operator: strings.TrimSpace(operator), Operands: operands}, nil
	}
	for _, operator := range []string{" >= ", " <= ", " == ", " != ", " > ", " < "} {
		if !strings.Contains(text, operator) {
			continue
		}
		parts := strings.SplitN(text, operator, 2)
		field := strings.TrimSpace(parts[0])
		if err := actionValidatePreconditionField(field); err != nil {
			return ActionPreconditionExpression{}, err
		}
		right, err := preconditionOperand(parts[1])
		if err != nil {
			return ActionPreconditionExpression{}, err
		}
		if operator != " == " && operator != " != " && right != "today" && !actionPreconditionFieldPattern.MatchString(right) {
			if _, err := recordmodel.CompareNormalizedNumbers(right, "0"); err != nil {
				return ActionPreconditionExpression{}, fmt.Errorf("comparison operand %q must be a field, number or today", right)
			}
		}
		return ActionPreconditionExpression{Field: field, Operator: strings.TrimSpace(operator), Operands: []string{right}}, nil
	}
	return ActionPreconditionExpression{}, fmt.Errorf("unsupported precondition grammar")
}

func preconditionOperand(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if strings.Trim(value, "\"'") != value {
		if len(value) < 2 || value[0] != value[len(value)-1] {
			return "", fmt.Errorf("unmatched comparison quotes")
		}
		value = strings.TrimSpace(value[1 : len(value)-1])
	}
	if value == "" {
		return "", fmt.Errorf("comparison value is empty")
	}
	return value, nil
}

func ActionValidatePreconditionExpression(value string) error {
	_, err := ActionParsePreconditionExpression(value)
	return err
}

func actionValidatePreconditionField(value string) error {
	if !actionPreconditionFieldPattern.MatchString(value) {
		return fmt.Errorf("invalid field %q", value)
	}
	return nil
}
