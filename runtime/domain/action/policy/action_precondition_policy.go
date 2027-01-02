package policy

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	actionvalidation "github.com/domainry/domainry-runtime/runtime/domain/action/validation"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// ActionCheckPreconditions evaluates the same grammar accepted at composition.
// All expressions see the locked source row and the same application-local day.
func ActionCheckPreconditions(action definitionmodel.ActionSchema, data map[string]any, now time.Time) error {
	for _, raw := range action.Preconditions {
		expr, err := actionvalidation.ActionParsePreconditionExpression(raw)
		if err != nil || !matchesPrecondition(expr, data, now) {
			return ActionPreconditionFailedError()
		}
	}
	return nil
}

func matchesPrecondition(expr actionvalidation.ActionPreconditionExpression, data map[string]any, now time.Time) bool {
	left := data[expr.Field]
	// An absent value must not satisfy a negative predicate.
	if left == nil {
		return false
	}
	if expr.Operator == "is present" {
		return !ActionRecordValueEmpty(left)
	}
	switch left.(type) {
	case string, int, int64, float32, float64, json.Number, bool:
	default:
		return false
	}
	value := strings.TrimSpace(fmt.Sprint(left))
	switch expr.Operator {
	case "in", "not in", "==", "!=":
		for _, item := range expr.Operands {
			if strings.EqualFold(value, item) {
				return expr.Operator == "in" || expr.Operator == "=="
			}
		}
		return expr.Operator == "not in" || expr.Operator == "!="
	}
	right := expr.Operands[0]
	var cmp int
	if right == "today" {
		date, ok := actionDateOnly(value, now.Location())
		if !ok {
			return false
		}
		cmp = strings.Compare(date, now.Format(time.DateOnly))
	} else {
		if field := expr.ComparisonField(); field != "" {
			if data[field] == nil {
				return false
			}
			right = strings.TrimSpace(fmt.Sprint(data[field]))
		}
		var err error
		cmp, err = recordmodel.CompareNormalizedNumbers(value, right)
		if err != nil {
			return false
		}
	}
	switch expr.Operator {
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	default:
		return false
	}
}

func ActionNextSelectOption(object definitionmodel.ObjectSchema, fieldKey, current string) (string, bool) {
	for _, field := range object.Fields {
		if field.Key != fieldKey {
			continue
		}
		options := ActionStringList(field.Config["options"])
		for index, option := range options {
			if option != current || index+1 >= len(options) {
				continue
			}
			return options[index+1], true
		}
		if len(options) > 0 && strings.TrimSpace(current) == "" {
			return options[0], true
		}
	}
	return "", false
}

// The project identifies the maker. A different owner, creator, or first
// user field is never evidence that the current actor is an independent checker.
func ActionValidateMakerChecker(action definitionmodel.ActionSchema, record recordmodel.Record, principal principalmodel.Principal) error {
	if !action.AssurancePolicy.Requires(definitionmodel.ActionAssuranceMakerChecker) {
		return nil
	}
	field := strings.TrimSpace(action.AssurancePolicy.MakerField)
	maker, _ := record.Data[field].(string)
	maker = strings.TrimSpace(maker)
	actor := strings.TrimSpace(principal.UserID)
	if !principal.Known || actor == "" || field == "" || maker == "" || maker == actor {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.action.maker_checker_denied"}
	}
	return nil
}

func ActionUniqueNonEmptyStrings(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}

func ActionCloneData(data map[string]any) map[string]any {
	out := make(map[string]any, len(data))
	for key, value := range data {
		out[key] = value
	}
	return out
}

// ActionApprovalMatches is shared by initial grant validation and the locked
// check. Missing fields cannot be represented by a printable sentinel.
func ActionApprovalMatches(policy *definitionmodel.ActionAssurancePolicy, row recordmodel.Record, version, hash string) bool {
	if policy == nil || version == "" || hash == "" {
		return false
	}
	current := row.Data[strings.TrimSpace(policy.ApprovalVersionField)]
	currentHash, _ := row.Data[strings.TrimSpace(policy.ApprovalHashField)].(string)
	switch current.(type) {
	case string, int, int64, json.Number:
		return currentHash == hash && fmt.Sprint(current) == version
	default:
		return false
	}
}

func ActionBoolValue(value any) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		text := strings.ToLower(strings.TrimSpace(typed))
		if text == "true" || text == "1" || text == "yes" {
			return true, true
		}
		if text == "false" || text == "0" || text == "no" {
			return false, true
		}
	}
	return false, false
}

func ActionPreconditionFailedError() error {
	return &apperror.AppError{Kind: apperror.KindBadRequest, Code: "backend.action.precondition_failed"}
}

func actionIsEmptyValue(value any) bool {
	if value == nil {
		return true
	}
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) == ""
}

func actionDateOnly(text string, zone *time.Location) (string, bool) {
	if _, err := time.Parse(time.DateOnly, text); err == nil {
		return text, true
	}
	instant, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return "", false
	}
	return instant.In(zone).Format(time.DateOnly), true
}
