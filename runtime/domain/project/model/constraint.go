package projectmodel

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// Constraint is a closed project declaration. Runtime owns index names,
// tenant isolation, per-record validation and database enforcement.
type Constraint struct {
	RelatedState      *RelatedState      `json:"related_state,omitempty"`
	RelatedLimit      *RelatedLimit      `json:"related_limit,omitempty"`
	RelatedAggregate  *RelatedAggregate  `json:"related_aggregate,omitempty"`
	ConditionalUnique *ConditionalUnique `json:"conditional_unique,omitempty"`
	TemporalExclusion *TemporalExclusion `json:"temporal_exclusion,omitempty"`
}

type ConditionalUnique struct {
	Fields          []string `json:"fields"`
	ConditionField  string   `json:"condition_field"`
	ConditionValues []string `json:"condition_values"`
}

type TemporalExclusion struct {
	ScopeFields      []string `json:"scope_fields"`
	StartField       string   `json:"start_field"`
	EndField         string   `json:"end_field"`
	StatusField      string   `json:"status_field,omitempty"`
	ExcludedStatuses []string `json:"excluded_statuses,omitempty"`
}

func (o Object) compileConstraints(objects map[string]Object) ([]definitionmodel.ValidationSchema, []Issue) {
	if len(o.Constraints) == 0 {
		return nil, nil
	}
	var issues []Issue
	add := func(code, path, message string) {
		issues = append(issues, Issue{Code: code, Pointer: path, Message: message})
	}
	var result []definitionmodel.ValidationSchema
	fingerprints := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(o.Constraints)) {
		rule := o.Constraints[key]
		path := "/objects/" + pointerToken(o.Key) + "/constraints/" + pointerToken(key)
		if !stableKeyPattern.MatchString(key) {
			add("project_model.constraint_key_invalid", path, "constraint key must be a stable lowercase identifier")
			continue
		}
		if _, exists := o.UniqueConstraints[key]; exists {
			add("project_model.constraint_key_duplicate", path, "key is already used by unique_constraints")
			continue
		}
		schema, err := rule.compile(o, objects)
		if err != nil {
			if schema.Type == "" {
				add("project_model.constraint_kind_required", path, err.Error())
			} else {
				add("project_model."+schema.Type+"_invalid", path+"/"+schema.Type, err.Error())
			}
			continue
		}
		// Scope and key order select an index access path but don't change the
		// logical invariant. Encode the unordered identity without delimiter collisions.
		config := maps.Clone(schema.Config)
		delete(config, "scope_fields") // already represented by the sorted key fields
		identity, err := json.Marshal([]any{schema.Type, slices.Sorted(slices.Values(schema.Fields)), config, schema.AggregateLimit, schema.RelationGuard})
		if err != nil {
			add("project_model.constraint_invalid", path, err.Error())
			continue
		}
		fingerprint := string(identity)
		if duplicate, exists := fingerprints[fingerprint]; exists {
			add("project_model.constraint_duplicate", path, "equivalent to "+duplicate)
			continue
		}
		fingerprints[fingerprint] = key
		schema.ObjectKey = o.Key
		schema.Key = o.Key + "." + schema.Type + "." + key
		if schema.RelationGuard != nil {
			schema.RelationGuard.Key = schema.Key
		}
		if schema.AggregateLimit != nil {
			schema.AggregateLimit.Key = schema.Key
		}
		result = append(result, schema)
	}
	return result, issues
}

func (rule Constraint) compile(object Object, objects map[string]Object) (definitionmodel.ValidationSchema, error) {
	var schema definitionmodel.ValidationSchema
	kinds := 0
	for _, present := range []bool{rule.ConditionalUnique != nil, rule.TemporalExclusion != nil, rule.RelatedAggregate != nil, rule.RelatedState != nil, rule.RelatedLimit != nil} {
		if present {
			kinds++
		}
	}
	if kinds != 1 {
		return schema, fmt.Errorf("declare exactly one constraint kind")
	}
	if rule.RelatedState != nil || rule.RelatedLimit != nil {
		return rule.compileRelationGuard(object, objects)
	}
	if a := rule.RelatedAggregate; a != nil {
		schema.Type = definitionmodel.RelatedAggregateValidation
		compiled, err := a.compile(object, objects)
		if err != nil {
			return schema, err
		}
		schema.AggregateLimit = compiled
		schema.Fields = []string{a.RelationField}
		if a.StatusField != "" {
			schema.Fields = append(schema.Fields, a.StatusField)
		}
		return schema, nil
	}
	if c := rule.ConditionalUnique; c != nil {
		schema.Type = "conditional_unique"
		if err := c.validate(object); err != nil {
			return schema, err
		}
		schema.Fields = slices.Clone(c.Fields)
		schema.Config = map[string]any{"condition_field": c.ConditionField, "condition_values": slices.Sorted(slices.Values(c.ConditionValues))}
		return schema, nil
	}
	c := rule.TemporalExclusion
	schema.Type = "temporal_exclusion"
	if err := c.validate(object); err != nil {
		return schema, err
	}
	schema.Fields = slices.Clone(c.ScopeFields)
	schema.Config = map[string]any{"scope_fields": slices.Clone(c.ScopeFields), "start_field": c.StartField, "end_field": c.EndField}
	if c.StatusField != "" {
		schema.Config["status_field"] = c.StatusField
		schema.Config["excluded_statuses"] = slices.Sorted(slices.Values(c.ExcludedStatuses))
	}
	return schema, nil
}

func (rule TemporalExclusion) validate(object Object) error {
	if rule.StartField == rule.EndField {
		return fmt.Errorf("start_field and end_field must be distinct")
	}
	for _, key := range []string{rule.StartField, rule.EndField} {
		f := object.Fields[key]
		if f.Type != "datetime" || !f.Required {
			return fmt.Errorf("boundary %q must be a required datetime", key)
		}
	}
	if len(rule.ScopeFields) == 0 {
		return fmt.Errorf("scope_fields requires at least one resource field")
	}
	seen := map[string]bool{rule.StartField: true, rule.EndField: true, rule.StatusField: true}
	for _, key := range rule.ScopeFields {
		f := object.Fields[key]
		if !f.Required || seen[key] {
			return fmt.Errorf("scope field %q must be required, distinct from other fields and used once", key)
		}
		switch f.Type {
		case "text", "integer", "select", "relation", "user", "email", "phone":
		default:
			return fmt.Errorf("scope field %q must identify a resource", key)
		}
		seen[key] = true
	}
	if rule.StatusField == "" && len(rule.ExcludedStatuses) == 0 {
		return nil
	}
	status := object.Fields[rule.StatusField]
	if status.Type != "select" || !status.Required || len(rule.ExcludedStatuses) == 0 || len(rule.ExcludedStatuses) >= len(status.Validation.Options) {
		return fmt.Errorf("status_field must be a required select with at least one included and one excluded status")
	}
	excluded := map[string]bool{}
	for _, value := range rule.ExcludedStatuses {
		if excluded[value] || !slices.Contains(status.Validation.Options, value) {
			return fmt.Errorf("unknown or duplicate excluded status %q", value)
		}
		excluded[value] = true
	}
	return nil
}

func (rule ConditionalUnique) validate(object Object) error {
	condition := object.Fields[rule.ConditionField]
	if condition.Type != "select" || !condition.Required || len(rule.ConditionValues) == 0 {
		return fmt.Errorf("condition_field must reference a required select and condition_values must contain at least one option")
	}
	values := map[string]bool{}
	for _, value := range rule.ConditionValues {
		if values[value] || !slices.Contains(condition.Validation.Options, value) {
			return fmt.Errorf("unknown or duplicate condition value %q", value)
		}
		values[value] = true
	}
	if len(rule.Fields) == 0 {
		return fmt.Errorf("conditional_unique requires at least one key field")
	}
	fields := map[string]bool{}
	for _, key := range rule.Fields {
		field, found := object.Fields[key]
		if !found || fields[key] || key == rule.ConditionField {
			return fmt.Errorf("unknown, duplicate or discriminator key field %q", key)
		}
		if !supportsOrdinaryIndex(field.Type) && field.Type != "relation" {
			return fmt.Errorf("field %q cannot be indexed", key)
		}
		if field.Unique {
			return fmt.Errorf("field %q is already unconditionally unique", key)
		}
		fields[key] = true
	}
	for _, existing := range object.UniqueConstraints {
		if len(existing.Fields) > 0 && !slices.ContainsFunc(existing.Fields, func(key string) bool { return !fields[key] }) {
			return fmt.Errorf("key is already covered by an unconditional unique constraint")
		}
	}
	return nil
}
