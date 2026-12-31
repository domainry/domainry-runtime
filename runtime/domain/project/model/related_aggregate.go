package projectmodel

import (
	"fmt"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// RelatedAggregate declares one direct, tenant-local child-to-parent limit.
// The only comparison is total <= parent limit.
type RelatedAggregate struct {
	RelationScope
	Aggregate  string `json:"aggregate"`
	ValueField string `json:"value_field,omitempty"`
	LimitField string `json:"limit_field"`
}

func (a RelatedAggregate) compile(child Object, objects map[string]Object) (*definitionmodel.AggregateLimit, error) {
	parent, statuses, err := a.RelationScope.resolve(child, objects)
	if err != nil {
		return nil, err
	}
	limit, err := parent.numericOperand(a.LimitField)
	if err != nil {
		return nil, err
	}
	rule := &definitionmodel.AggregateLimit{
		Child: child.Key, Parent: parent.Key, RelationField: a.RelationField, Aggregate: a.Aggregate, Limit: limit,
		StatusField: a.StatusField, IncludedStatuses: statuses,
	}
	switch a.Aggregate {
	case "count":
		if a.ValueField != "" || limit.Type != "integer" || limit.Unit != "" {
			return nil, fmt.Errorf("count needs an integer limit without a unit and no value_field")
		}
	case "sum":
		value, err := child.matchingOperand(a.ValueField, limit)
		if err != nil {
			return nil, err
		}
		rule.Value = value
	default:
		return nil, fmt.Errorf("aggregate must be count or sum")
	}
	return rule, nil
}
