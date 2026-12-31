package projectvalidation

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	projectmodel "github.com/domainry/domainry-runtime/runtime/domain/project/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

var recordPolicyKey = regexp.MustCompile(`^[a-z][a-z0-9_.-]*$`)

// recordPolicyCheck closes references against the storage model and the
// project's own handlers, before any schema or business data is written.
type recordPolicyCheck struct {
	object   projectmodel.Object
	handlers map[string]runtimeext.HandlerDescriptor
	keys     map[string]bool
	add      func(string, string, string)
}

func validateRecordPolicies(model projectmodel.Model, schemas map[string]definitionmodel.ObjectSchema, sets []runtimeext.RecordPolicySet, handlers map[string]runtimeext.HandlerDescriptor, permissions map[string]bool, add func(string, string, string)) {
	for _, set := range sets {
		path := "/definitions/record_policies/" + set.ObjectKey
		object, found := model.Objects[set.ObjectKey]
		if !found {
			add("project_definition.record_policy_object_unknown", path, "record policy requires a project object")
			continue
		}
		if object.LedgerPolicy != nil {
			add("project_definition.ledger_record_policy", path, "ledger entries bypass ordinary mutations. Enforce business rules in the account Action")
			continue
		}
		check := recordPolicyCheck{object: object, handlers: handlers, keys: map[string]bool{}, add: add}
		if set.StateMachine == nil && len(set.RequireWhen) == 0 && len(set.FieldLocks) == 0 && len(set.CompareFields) == 0 && len(set.RequireTrue) == 0 && len(set.AtLeastOneOf) == 0 && len(set.ThresholdPermissions) == 0 {
			check.invalid(path, "declare at least one policy")
		}
		if machine := set.StateMachine; machine != nil {
			check.machine(path+"/state_machine", set.ObjectKey, machine)
		}
		for i, rule := range set.RequireWhen {
			check.requireWhen(fmt.Sprintf("%s/require_when/%d", path, i), rule)
		}
		for i, rule := range set.ThresholdPermissions {
			base := fmt.Sprintf("%s/threshold_permissions/%d", path, i)
			check.key(base, rule.Key)
			if !permissions[rule.Permission] {
				check.invalid(base+"/permission", "permission must be published by the project or module registry")
			}
			if err := recordvalidation.CheckThresholdPermission(schemas[set.ObjectKey], rule); err != nil {
				check.invalid(base, err.Error())
			}
		}
		for i, rule := range set.AtLeastOneOf {
			base := fmt.Sprintf("%s/at_least_one_of/%d", path, i)
			check.key(base, rule.Key)
			check.fields(base+"/fields", rule.Fields, true)
			if len(rule.Fields) < 2 {
				check.invalid(base+"/fields", "at_least_one_of requires at least two optional relations")
			}
			for j, key := range rule.Fields {
				field, ok := recordvalidation.RecordRelationField(schemas[set.ObjectKey], key)
				_, declared := schemas[recordvalidation.RecordRelationTarget(field)]
				if !ok || field.Required || !declared {
					check.invalid(fmt.Sprintf("%s/fields/%d", base, j), "expected an optional static relation to a project object")
				}
			}
		}
		for i, rule := range set.CompareFields {
			base := fmt.Sprintf("%s/compare_fields/%d", path, i)
			check.key(base, rule.Key)
			if err := recordvalidation.CheckFieldComparison(schemas[set.ObjectKey], rule); err != nil {
				check.invalid(base, err.Error())
			}
		}
		for i, rule := range set.RequireTrue {
			base := fmt.Sprintf("%s/require_true/%d", path, i)
			check.key(base, rule.Key)
			field := object.Fields[rule.Field]
			if field.Type != "boolean" || len(field.Default) > 0 {
				check.invalid(base+"/field", "require_true requires a boolean field without a default")
			}
		}
		for i, rule := range set.FieldLocks {
			base := fmt.Sprintf("%s/field_locks/%d", path, i)
			check.key(base, rule.Key)
			check.options(base+"/states", rule.StateField, rule.States)
			check.fields(base+"/fields", rule.Fields, true)
		}
	}
}

func (v recordPolicyCheck) invalid(path, message string) {
	v.add("project_definition.record_policy_invalid", path, message)
}

func (v recordPolicyCheck) key(path, key string) {
	if !recordPolicyKey.MatchString(key) || v.keys[key] {
		v.invalid(path+"/key", fmt.Sprintf("invalid or duplicate rule key %q", key))
	}
	v.keys[key] = true
}

func (v recordPolicyCheck) fields(path string, keys []string, required bool) {
	if required && len(keys) == 0 {
		v.invalid(path, "at least one field is required")
	}
	seen := make(map[string]bool, len(keys))
	for i, key := range keys {
		if _, ok := v.object.Fields[key]; !ok || seen[key] {
			v.invalid(fmt.Sprintf("%s/%d", path, i), fmt.Sprintf("unknown or duplicate field %q", key))
		}
		seen[key] = true
	}
}

func (v recordPolicyCheck) options(path, fieldKey string, options []string) {
	field := v.object.Fields[fieldKey]
	if field.Type != "select" || len(options) == 0 {
		v.invalid(path, fmt.Sprintf("expected options of a select field, got %q", fieldKey))
		return
	}
	seen := make(map[string]bool, len(options))
	for _, option := range options {
		if option == "" || option == "*" || seen[option] || !slices.Contains(field.Validation.Options, option) {
			v.invalid(path, fmt.Sprintf("unknown, wildcard or duplicate option %q for %s", option, fieldKey))
		}
		seen[option] = true
	}
}

func (v recordPolicyCheck) requireWhen(path string, rule runtimeext.RequireWhen) {
	v.key(path, rule.Key)
	v.fields(path+"/required_fields", rule.RequiredFields, true)
	field, ok := v.object.Fields[rule.Field]
	if !ok {
		v.invalid(path+"/field", fmt.Sprintf("unknown condition field %q", rule.Field))
		return
	}
	predicates := 0
	if len(rule.OneOf) > 0 {
		predicates++
		v.options(path+"/one_of", rule.Field, rule.OneOf)
	}
	if rule.EqualsBool != nil {
		predicates++
		if field.Type != "boolean" {
			v.invalid(path+"/equals_bool", "boolean predicate requires a boolean field")
		}
	}
	if rule.Missing {
		predicates++
	}
	if predicates != 1 {
		v.invalid(path, "choose exactly one of one_of, equals_bool or missing")
	}
}

func (v recordPolicyCheck) machine(path, objectKey string, machine *runtimeext.StateMachine) {
	v.key(path, machine.Key)
	field := v.object.Fields[machine.Field]
	if field.Type != "select" || !field.Required {
		v.invalid(path+"/field", "state must be a required select field")
	}
	v.options(path+"/initial", machine.Field, []string{machine.Initial})
	if len(field.Default) != 0 {
		var initial string
		if json.Unmarshal(field.Default, &initial) != nil || initial != machine.Initial {
			v.invalid(path+"/initial", "initial state conflicts with the field default")
		}
	}
	if len(machine.Transitions) == 0 {
		v.invalid(path+"/transitions", "at least one transition is required")
	}
	lifecycle := v.object.LifecyclePolicy
	soft := machine.Field == "status" && lifecycle != nil && lifecycle.Mode == definitionmodel.ObjectLifecycleSoftDeleteOnly
	if soft && machine.Initial == "deleted" {
		v.invalid(path+"/initial", "a lifecycle cannot start deleted")
	}
	edges := map[[2]string]bool{}
	for i, edge := range machine.Transitions {
		base := fmt.Sprintf("%s/transitions/%d", path, i)
		v.options(base+"/from", machine.Field, []string{edge.From})
		v.options(base+"/to", machine.Field, []string{edge.To})
		pair := [2]string{edge.From, edge.To}
		if edge.From == edge.To || edges[pair] {
			v.invalid(base, "duplicate transition or self transition")
		}
		edges[pair] = true
		v.fields(base+"/required_fields", edge.RequiredFields, false)
		v.fields(base+"/unchanged_fields", edge.UnchangedFields, false)
		if slices.Contains(edge.UnchangedFields, machine.Field) {
			v.invalid(base+"/unchanged_fields", "a transition cannot freeze its state field")
		}
		operations := []string{runtimeext.ObjectCapabilityUpdate, runtimeext.ObjectCapabilityConditionalUpdate}
		if soft && edge.To == "deleted" {
			operations = []string{runtimeext.ObjectCapabilityDelete}
		}
		if soft && edge.From == "deleted" {
			operations = []string{runtimeext.ObjectCapabilityRestore}
			if edge.To != lifecycle.RestoreTarget() {
				v.invalid(base+"/to", "a restore transition must target the configured restore_status")
			}
		}
		handler := v.handlers[edge.ActionKey]
		if handler.OrderedClaim != nil && handler.ObjectKey == objectKey && handler.OrderedClaim.AllowsTransition(machine.Field, edge.From, edge.To) {
			continue
		}
		if !v.canTransition(objectKey, edge.ActionKey, operations) {
			v.invalid(base+"/action_key", fmt.Sprintf("%q must be a record handler on %s with one of the operations %v", edge.ActionKey, objectKey, operations))
		}
	}
}

func (v recordPolicyCheck) canTransition(objectKey, actionKey string, operations []string) bool {
	handler, ok := v.handlers[actionKey]
	if !ok || handler.ObjectKey != objectKey {
		return false
	}
	switch handler.Kind {
	case runtimeext.HandlerKindTransitionState, runtimeext.HandlerKindRecordUpdate, runtimeext.HandlerKindConditionalUpdate, runtimeext.HandlerKindRecordOperation:
	default:
		return false
	}
	for _, capability := range handler.ObjectCapabilities {
		if capability.ObjectKey == objectKey {
			for _, op := range operations {
				if slices.Contains(capability.Operations, op) {
					return true
				}
			}
		}
	}
	return false
}
