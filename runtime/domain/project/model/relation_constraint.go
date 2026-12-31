package projectmodel

import (
	"fmt"
	"slices"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// RelationScope selects live children on one required project relation.
type RelationScope struct {
	RelationField    string   `json:"relation_field"`
	StatusField      string   `json:"status_field,omitempty"`
	IncludedStatuses []string `json:"included_statuses,omitempty"`
}

func (s RelationScope) resolve(child Object, objects map[string]Object) (Object, []string, error) {
	relation := child.Fields[s.RelationField]
	parent, found := objects[relationFieldTarget(relation)]
	if child.runtimeOwnsField(s.RelationField) || !found || relation.Type != "relation" || !relation.Required || parent.Key == child.Key {
		return Object{}, nil, fmt.Errorf("relation_field must be a required direct relation to a different project object")
	}
	if s.StatusField == "" && len(s.IncludedStatuses) == 0 {
		return parent, nil, nil
	}
	statuses, err := child.guardOptions(s.StatusField, s.IncludedStatuses)
	if err != nil {
		return Object{}, nil, fmt.Errorf("status_field and included_statuses: %w", err)
	}
	return parent, statuses, nil
}

func (o Object) guardOptions(key string, values []string) ([]string, error) {
	field := o.Fields[key]
	if o.runtimeOwnsField(key) || field.Type != "select" || !field.Required || len(values) == 0 {
		return nil, fmt.Errorf("expected a required select and a nonempty set of options")
	}
	result := slices.Sorted(slices.Values(values))
	for i, value := range result {
		if !slices.Contains(field.Validation.Options, value) || i > 0 && value == result[i-1] {
			return nil, fmt.Errorf("unknown or duplicate option %q", value)
		}
	}
	return result, nil
}

func (o Object) matchingOperand(key string, limit definitionmodel.RelationOperand) (definitionmodel.RelationOperand, error) {
	value, err := o.numericOperand(key)
	if err != nil {
		return value, err
	}
	if value.Type != limit.Type || value.Unit == "" || value.Unit != limit.Unit {
		return value, fmt.Errorf("expected matching types and the same explicit currency code or integer unit")
	}
	return value, nil
}
func (o Object) numericOperand(key string) (definitionmodel.RelationOperand, error) {
	f := o.Fields[key]
	var result definitionmodel.RelationOperand
	if o.runtimeOwnsField(key) || !f.Required || f.Type != "integer" && f.Type != "currency" {
		return result, fmt.Errorf("%s.%s must be a required integer or currency field", o.Key, key)
	}
	result = definitionmodel.RelationOperand{Key: key, Type: f.Type, Unit: f.Unit}
	if f.Type == "integer" {
		return result, nil
	}
	p, err := o.FieldPolicies[key].compile(f)
	if err != nil || o.FieldPolicies[key].Numeric == nil {
		return result, fmt.Errorf("%s.%s requires a numeric field policy and explicit currency code", o.Key, key)
	}
	config, err := recordmodel.RecordNormalizeDecimalConfig(p.config)
	if err != nil || config.CurrencyCode == recordmodel.RecordDecimalDefaultCurrencyCode {
		return result, fmt.Errorf("%s.%s requires an explicit currency code", o.Key, key)
	}
	result.Unit, result.Precision, result.Scale = config.CurrencyCode, config.Precision, config.Scale
	return result, nil
}

// Attach a reverse dependency to the parent. Iterate the original child
// declarations in model order, never recursively through generated rules.
func attachRelationDependencies(objects []definitionmodel.ObjectSchema) {
	byKey := make(map[string]*definitionmodel.ObjectSchema, len(objects))
	for i := range objects {
		byKey[objects[i].Key] = &objects[i]
	}
	for _, child := range objects {
		for _, rule := range child.Validations {
			if g := rule.RelationGuard; g != nil && g.Child == child.Key {
				parent := byKey[g.Parent]
				parent.Validations = append(parent.Validations, definitionmodel.ValidationSchema{
					Key: rule.Key + ".parent", ObjectKey: g.Parent, Type: rule.Type, Fields: []string{g.Target.Key}, RelationGuard: g.Clone(),
				})
				continue
			}
			a := rule.AggregateLimit
			if a == nil || a.Child != child.Key {
				continue
			}
			parent := byKey[a.Parent]
			parent.Validations = append(parent.Validations, definitionmodel.ValidationSchema{
				Key: rule.Key + ".parent", ObjectKey: a.Parent, Type: rule.Type,
				Fields: []string{a.Limit.Key}, AggregateLimit: a.Clone(),
			})
		}
	}
}
