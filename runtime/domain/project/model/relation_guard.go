package projectmodel

import (
	"fmt"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

type RelatedState struct {
	RelationScope
	TargetField   string   `json:"target_field"`
	AllowedValues []string `json:"allowed_values"`
}

type RelatedLimit struct {
	RelationScope
	ValueField string `json:"value_field"`
	LimitField string `json:"limit_field"`
}

func (rule Constraint) compileRelationGuard(child Object, objects map[string]Object) (definitionmodel.ValidationSchema, error) {
	var schema definitionmodel.ValidationSchema
	var scope RelationScope
	if state := rule.RelatedState; state != nil {
		scope, schema.Type = state.RelationScope, definitionmodel.RelatedStateValidation
	} else {
		scope, schema.Type = rule.RelatedLimit.RelationScope, definitionmodel.RelatedLimitValidation
	}
	parent, statuses, err := scope.resolve(child, objects)
	if err != nil {
		return schema, err
	}
	guard := &definitionmodel.RelationGuard{
		Child: child.Key, Parent: parent.Key, RelationField: scope.RelationField,
		StatusField: scope.StatusField, IncludedStatuses: statuses,
	}
	schema.Fields = []string{scope.RelationField}
	if scope.StatusField != "" {
		schema.Fields = append(schema.Fields, scope.StatusField)
	}
	if state := rule.RelatedState; state != nil {
		guard.Target = definitionmodel.RelationOperand{Key: state.TargetField, Type: "select"}
		guard.AllowedValues, err = parent.guardOptions(state.TargetField, state.AllowedValues)
		if err != nil {
			return schema, fmt.Errorf("target_field and allowed_values: %w", err)
		}
	} else {
		limit := rule.RelatedLimit
		guard.Target, err = parent.numericOperand(limit.LimitField)
		if err != nil {
			return schema, err
		}
		guard.Value, err = child.matchingOperand(limit.ValueField, guard.Target)
		if err != nil {
			return schema, err
		}
		schema.Fields = append(schema.Fields, limit.ValueField)
	}
	schema.RelationGuard = guard
	return schema, nil
}
