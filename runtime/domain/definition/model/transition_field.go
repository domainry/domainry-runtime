package definitionmodel

// BindStateMachineFields projects code-owned state coordinates onto a private
// catalog. Persisted model definitions remain independent of Go registrations.
func BindStateMachineFields(objects map[string]ObjectSchema, sets []RecordPolicySet) {
	for _, set := range sets {
		object, ok := objects[set.ObjectKey]
		if !ok || set.StateMachine == nil {
			continue
		}
		object.StateMachineField = set.StateMachine.Field
		objects[set.ObjectKey] = object
	}
}

// TransitionField is shared by rule validation and execution. An explicit
// project state machine takes precedence over conventional field names.
// Never infer a transition from an unrelated select such as priority.
func (o ObjectSchema) TransitionField() string {
	if o.StateMachineField != "" {
		return o.StateMachineField
	}
	for _, key := range []string{"status", "state", "current_stage", "stage", "lifecycle"} {
		for _, f := range o.Fields {
			if f.Key == key && len(f.Validation.Options) != 0 {
				return key
			}
		}
	}
	return ""
}
