package validation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// RecordActionAccess evaluates the actual actor's permission on a concrete
// record, including its owner and related scope. A write grant for a Handler
// effect never substitutes for the threshold permission.
type RecordActionAccess func(context.Context, principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record, string) (bool, error)

func CheckThresholdPermission(object definitionmodel.ObjectSchema, rule definitionmodel.ThresholdPermission) error {
	field, found := findFieldSchema(object, rule.Field)
	if !found || field.Type != "integer" && field.Type != "currency" && field.Type != "percent" {
		return fmt.Errorf("threshold requires an integer, currency or percent field")
	}
	if rule.Operator != definitionmodel.CompareGT && rule.Operator != definitionmodel.CompareGTE {
		return fmt.Errorf("threshold operator must be gt or gte")
	}
	prefix, action, ok := strings.Cut(rule.Permission, ".")
	if !ok || prefix != object.Key || action == "" || strings.ContainsAny(action, "*. \t\r\n") {
		return fmt.Errorf("permission must reference an action on %s", object.Key)
	}
	seen := map[string]bool{}
	for _, op := range rule.Operations {
		switch op {
		case "create", "update", "restore", "delete":
		default:
			return fmt.Errorf("unsupported threshold operation %q", op)
		}
		if seen[op] {
			return fmt.Errorf("duplicate threshold operation %q", op)
		}
		seen[op] = true
	}
	if _, err := json.Marshal(json.Number(rule.Threshold)); err != nil || rule.Threshold == "" {
		return fmt.Errorf("threshold must be an exact numeric string")
	}
	normalized, err := RecordNormalizeFieldValue(field, rule.Threshold)
	if err != nil {
		return fmt.Errorf("invalid threshold for %s", field.Key)
	}
	if cmp, err := recordmodel.CompareNormalizedNumbers(fmt.Sprint(normalized), rule.Threshold); err != nil || cmp != 0 {
		return fmt.Errorf("threshold must be representable without rounding on %s", field.Key)
	}
	return nil
}

func (c ProjectPolicyCatalog) ValidateThresholds(ctx context.Context, object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, actor principalmodel.Principal, access RecordActionAccess) error {
	for _, rule := range c.objects[object.Key].thresholds {
		if len(rule.Operations) != 0 && !slices.Contains(rule.Operations, change.Operation) {
			continue
		}
		if err := CheckThresholdPermission(object, rule); err != nil {
			return stateMachineError(apperror.KindBadRequest, "backend.policy.threshold_invalid", "policy", rule.Key)
		}
		field, _ := findFieldSchema(object, rule.Field)
		matched, err := thresholdReached(field, rule, change.Before, change.Candidate.Data)
		if err != nil {
			return err
		}
		if !matched {
			continue
		}
		deny := func() error {
			return stateMachineError(apperror.KindForbidden, "backend.policy.threshold_permission_required", "policy", rule.Key, "field", rule.Field, "permission", rule.Permission)
		}
		if !actor.HasExactPermission(rule.Permission) || access == nil {
			return deny()
		}
		// Check both scopes when either value triggers the rule. A reduction or
		// reassignment cannot move a protected write into a more permissive scope.
		_, action, _ := strings.Cut(rule.Permission, ".")
		for _, data := range []map[string]any{change.Before, change.Candidate.Data} {
			if data == nil {
				continue
			}
			row := change.Candidate
			row.Data = data
			allowed, err := access(ctx, actor, object, row, action)
			if err != nil {
				return err
			}
			if !allowed {
				return deny()
			}
		}
	}
	return nil
}

func thresholdReached(field definitionmodel.FieldSchema, rule definitionmodel.ThresholdPermission, images ...map[string]any) (bool, error) {
	for _, data := range images {
		if RecordIsEmptyValue(data[field.Key]) {
			continue
		}
		normalized, err := RecordNormalizeFieldValue(field, data[field.Key])
		if err != nil {
			return false, err
		}
		cmp, err := recordmodel.CompareNormalizedNumbers(fmt.Sprint(normalized), rule.Threshold)
		if err != nil {
			return false, validationError("backend.validation.number", "field", field.Key)
		}
		if cmp > 0 || cmp == 0 && rule.Operator == definitionmodel.CompareGTE {
			return true, nil
		}
	}
	return false, nil
}
