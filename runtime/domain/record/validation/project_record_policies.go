package validation

import (
	"slices"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

// ProjectPolicyCatalog is built once from the checked project registry. It is
// separate from physical schema and the model.json content hash.
type ProjectPolicyCatalog struct {
	objects map[string]objectPolicy
}

type objectPolicy struct {
	thresholds  []definitionmodel.ThresholdPermission
	relations   []definitionmodel.AtLeastOneOf
	stateField  string
	initial     string
	edges       map[[2]string]definitionmodel.Transition
	actions     map[string]bool
	conditions  []definitionmodel.RequireWhen
	comparisons []definitionmodel.CompareFields
	assertions  []definitionmodel.RequireTrue
	locks       []definitionmodel.FieldLock
}

func NewProjectPolicyCatalog(sets []definitionmodel.RecordPolicySet) ProjectPolicyCatalog {
	catalog := ProjectPolicyCatalog{objects: make(map[string]objectPolicy, len(sets))}
	for _, set := range sets {
		policy := objectPolicy{comparisons: slices.Clone(set.CompareFields), assertions: slices.Clone(set.RequireTrue)}
		if machine := set.StateMachine; machine != nil {
			policy.initial, policy.stateField = machine.Initial, machine.Field
			policy.edges = make(map[[2]string]definitionmodel.Transition, len(machine.Transitions))
			policy.actions = make(map[string]bool, len(machine.Transitions))
			for _, edge := range machine.Transitions {
				edge.RequiredFields = slices.Clone(edge.RequiredFields)
				edge.UnchangedFields = slices.Clone(edge.UnchangedFields)
				policy.edges[[2]string{edge.From, edge.To}] = edge
				policy.actions[edge.ActionKey] = true
			}
		}
		for _, rule := range set.ThresholdPermissions {
			rule.Operations = slices.Clone(rule.Operations)
			policy.thresholds = append(policy.thresholds, rule)
		}
		for _, rule := range set.AtLeastOneOf {
			rule.Fields = slices.Clone(rule.Fields)
			policy.relations = append(policy.relations, rule)
		}
		for _, rule := range set.RequireWhen {
			rule.OneOf = slices.Clone(rule.OneOf)
			rule.RequiredFields = slices.Clone(rule.RequiredFields)
			if rule.EqualsBool != nil {
				value := *rule.EqualsBool
				rule.EqualsBool = &value
			}
			policy.conditions = append(policy.conditions, rule)
		}
		for _, lock := range set.FieldLocks {
			lock.Fields = slices.Clone(lock.Fields)
			lock.States = slices.Clone(lock.States)
			policy.locks = append(policy.locks, lock)
		}
		catalog.objects[set.ObjectKey] = policy
	}
	return catalog
}

// PrepareImport checks the source cells before a permissive CSV coercion
// (e.g. "yes" to true) can erase the original type evidence.
func (c ProjectPolicyCatalog) PrepareImport(objectKey string, fields map[string]any, raw map[string]string) error {
	for _, rule := range c.objects[objectKey].assertions {
		if text := raw[rule.Field]; text != "" && text != "true" && text != "false" {
			return validationError("backend.validation.boolean", "field", rule.Field)
		}
	}
	return c.PrepareInput(objectKey, fields, true)
}

// PrepareInput checks raw types before coercion. Only an omitted state on
// the original create input receives Initial. Later candidates cannot reset it.
func (c ProjectPolicyCatalog) PrepareInput(objectKey string, fields map[string]any, creating bool) error {
	p := c.objects[objectKey]
	for _, rule := range p.assertions {
		if value := fields[rule.Field]; value != nil {
			if _, ok := value.(bool); !ok {
				return validationError("backend.validation.boolean", "field", rule.Field)
			}
		}
	}
	if p.stateField == "" {
		return nil
	}
	value, supplied := fields[p.stateField]
	if !supplied && creating && fields != nil {
		fields[p.stateField] = p.initial
		return nil
	}
	if supplied && RecordIsEmptyValue(value) {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.state_required", "field", p.stateField)
	}
	if creating && value != p.initial {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.initial_state_required", "field", p.stateField)
	}
	return nil
}

// Validate evaluates only the complete normalized candidate. The action key is
// derived by the application layer from the authorized invocation.
func (c ProjectPolicyCatalog) Validate(object definitionmodel.ObjectSchema, before, next map[string]any, operation, actionKey string, actor principalmodel.Principal) error {
	change := recordmodel.Record{}.PolicyChange(operation, before, next)
	change.ActionKey = actionKey
	return c.ValidateChange(object, change, actor)
}

func (c ProjectPolicyCatalog) ValidateChange(object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, actor principalmodel.Principal) error {
	before, next, operation := change.Before, change.Candidate.Data, change.Operation
	p, found := c.objects[object.Key]
	if !found {
		return nil
	}
	if p.stateField != "" {
		if err := p.validateState(object, change, actor); err != nil {
			return err
		}
	}
	for _, lock := range p.locks {
		state, ok := before[lock.StateField].(string)
		if !ok || !slices.Contains(lock.States, state) {
			continue
		}
		for _, key := range lock.Fields {
			field, exists := findFieldSchema(object, key)
			if !exists || change.TranslationFields[key] || !sameProtectedValue(field, before[key], next[key]) {
				return stateMachineError(apperror.KindForbidden, "backend.policy.immutable_after_status", "policy", lock.Key, "field", key, "status", state)
			}
		}
	}
	if operation == "delete" {
		return nil
	}
	for _, rule := range p.relations {
		if !slices.ContainsFunc(rule.Fields, func(key string) bool { return !RecordIsEmptyValue(next[key]) }) {
			return stateMachineError(apperror.KindBadRequest, "backend.policy.relation_context_required", "policy", rule.Key)
		}
	}
	for _, rule := range p.conditions {
		if !requirementMatches(rule, next[rule.Field]) {
			continue
		}
		for _, key := range rule.RequiredFields {
			if RecordIsEmptyValue(next[key]) {
				return stateMachineError(apperror.KindBadRequest, "backend.policy.required_when", "policy", rule.Key, "field", key)
			}
		}
	}
	for _, rule := range p.comparisons {
		if err := validateFieldComparison(object, rule, next); err != nil {
			return err
		}
	}
	for _, rule := range p.assertions {
		value, ok := next[rule.Field].(bool)
		if !ok || !value {
			return stateMachineError(apperror.KindBadRequest, "backend.policy.require_true", "policy", rule.Key, "field", rule.Field)
		}
	}
	return nil
}

func requirementMatches(rule definitionmodel.RequireWhen, value any) bool {
	switch {
	case rule.Missing:
		return RecordIsEmptyValue(value)
	case rule.EqualsBool != nil:
		actual, ok := value.(bool)
		return ok && actual == *rule.EqualsBool
	default:
		actual, ok := value.(string)
		return ok && slices.Contains(rule.OneOf, actual)
	}
}

func (p objectPolicy) validateState(object definitionmodel.ObjectSchema, change recordmodel.PolicyChange, actor principalmodel.Principal) error {
	before, next, operation, actionKey := change.Before, change.Candidate.Data, change.Operation, change.ActionKey
	to, _ := next[p.stateField].(string)
	if operation == "create" {
		if to != p.initial {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.initial_state_required", "field", p.stateField)
		}
		return nil
	}
	from, _ := before[p.stateField].(string)
	if from == "" || to == "" {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.state_required", "field", p.stateField)
	}
	if from == to && !p.actions[actionKey] {
		return nil
	}
	edge, ok := p.edges[[2]string{from, to}]
	if !ok {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.invalid_transition", "field", p.stateField, "from", from, "to", to)
	}
	if actionKey != edge.ActionKey || !actor.HasPermission(edge.ActionKey) {
		return stateMachineError(apperror.KindForbidden, "backend.transition.action_required", "field", p.stateField)
	}
	for _, key := range edge.RequiredFields {
		if RecordIsEmptyValue(next[key]) {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.required_field", "field", key)
		}
	}
	for _, key := range edge.UnchangedFields {
		field, exists := findFieldSchema(object, key)
		if !exists || change.TranslationFields[key] || !sameProtectedValue(field, before[key], next[key]) {
			return stateMachineError(apperror.KindForbidden, "backend.transition.field_changed", "field", key)
		}
	}
	return nil
}

// RetainedRelations adds only unchanged references required by a declared
// group. The update planner already validates every changed relation.
func (c ProjectPolicyCatalog) RetainedRelations(objectKey string, before, next map[string]any) map[string]any {
	var retained map[string]any
	for _, rule := range c.objects[objectKey].relations {
		for _, key := range rule.Fields {
			id, ok := next[key].(string)
			if !ok || RecordIsEmptyValue(id) || before[key] != id {
				continue
			}
			if retained == nil {
				retained = make(map[string]any)
			}
			retained[key] = id
		}
	}
	return retained
}
