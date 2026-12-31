package projectvalidation

import (
	"fmt"
	"slices"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// The registered Action owns the entire selection. A missing filter field
// must fail composition, never disappear during list-query normalization.
func checkOrderedClaim(handler runtimeext.HandlerDescriptor, object definitionmodel.ObjectSchema, sets []runtimeext.RecordPolicySet) error {
	grant := handler.OrderedClaim
	if grant == nil {
		return nil
	}
	if object.Key == "" || object.AuthorizationParent != nil || object.LedgerPolicy != nil ||
		object.LifecyclePolicy != nil && object.LifecyclePolicy.Mode == definitionmodel.ObjectLifecycleAppendOnly {
		return fmt.Errorf("ordered claim requires an independently authorized, updatable object")
	}
	fields := map[string]definitionmodel.FieldSchema{}
	for _, f := range object.Fields {
		if f.DisabledAt == "" {
			fields[f.Key] = f
		}
	}
	for _, key := range []string{grant.PriorityField, grant.SequenceField} {
		if f := fields[key]; f.Type != "integer" || !f.Required {
			return fmt.Errorf("%s must be a required integer", key)
		}
	}
	actor := fields[grant.ClaimedByField]
	if (actor.Type != "text" && actor.Type != "user") || actor.Required || actor.Unique || actor.GeneratedCode.Enabled() || actor.Default != nil || actor.DefaultValue != nil {
		return fmt.Errorf("claimant must be an optional, non-unique text or user field without a default")
	}
	checkOption := func(key, value string) bool {
		f := fields[key]
		return f.Type == "select" && f.Required && slices.Contains(f.Validation.Options, value)
	}
	if grant.QueueField != "" && !checkOption(grant.QueueField, grant.QueueValue) {
		return fmt.Errorf("queue must select a declared option of a required select field")
	}
	if !checkOption(grant.StatusField, grant.ClaimedStatus) {
		return fmt.Errorf("claimed status must be a declared option of a required select field")
	}
	for _, source := range grant.EligibleStatuses {
		if !checkOption(grant.StatusField, source) {
			return fmt.Errorf("eligible status %q is not declared", source)
		}
		for _, set := range sets {
			machine := set.StateMachine
			if set.ObjectKey != object.Key || machine == nil || machine.Field != grant.StatusField {
				continue
			}
			if !slices.ContainsFunc(machine.Transitions, func(edge definitionmodel.Transition) bool {
				return edge.From == source && edge.To == grant.ClaimedStatus && edge.ActionKey == handler.ActionKey
			}) {
				return fmt.Errorf("missing claim transition from %q for %s", source, handler.ActionKey)
			}
		}
	}
	return nil
}
