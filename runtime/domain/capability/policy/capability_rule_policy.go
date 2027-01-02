package policy

import (
	"fmt"
	"strings"

	capabilitycontract "github.com/domainry/domainry-runtime/runtime/domain/capability/contract"
)

// CapabilityValidateRule checks only record policy. Project-specific
// decisions belong to the project's typed action handlers.
func CapabilityValidateRule(capabilityKind string, config map[string]any, data map[string]any) error {
	switch capabilitycontract.CapabilityKind(strings.TrimSpace(capabilityKind)) {
	case capabilitycontract.CapabilityStateMachine:
		return validateStateMachineCapability(config, data)
	default:
		return validationError("backend.capability.kind_unsupported", "kind", strings.TrimSpace(capabilityKind))
	}
}

func validateStateMachineCapability(config map[string]any, data map[string]any) error {
	stateField, _ := stringConfig(config, "state_field")
	if stateField == "" {
		stateField = "state"
	}
	allowedTransitions := stringListAny(config["allowed_from"])
	if len(allowedTransitions) == 0 {
		return nil
	}
	value, exists := data[stateField]
	if !exists || value == nil {
		return nil
	}
	current := strings.TrimSpace(fmt.Sprint(value))
	if current != "" && !containsString(allowedTransitions, current) {
		return validationError("backend.capability.state_transition_denied",
			"state", current)
	}
	return nil
}

// CapabilityApplyOperation executes a side-effect operation for a capability.
// Returns a patch to merge into the record data, or an error.
func CapabilityApplyOperation(operation string, config map[string]any, data map[string]any) (map[string]any, error) {
	switch strings.TrimSpace(operation) {
	case "transition_state":
		return applyTransitionState(config, data)
	case "adjust_numeric":
		return applyAdjustNumeric(config, data)
	case "aggregate_records":
		// Aggregation result is injected by the service layer; domain only validates config.
		return nil, nil
	case "emit_audit":
		// Audit emission is a side effect handled by the service layer.
		return nil, nil
	case "notify":
		// Notification dispatch is handled by the service layer.
		return nil, nil
	case "validate_condition":
		return applyValidateCondition(config, data)
	default:
		return nil, validationError("backend.capability.kind_unsupported", "kind", strings.TrimSpace(operation))
	}
}

// applyTransitionState performs a guarded state field transition.
// Config keys:
//   - state_field  (default: "state")   — field name to update
//   - to           (required)           — target state value
//   - allowed_from (optional []string)  — allowed source states; empty = any
func applyTransitionState(config map[string]any, data map[string]any) (map[string]any, error) {
	stateField, _ := stringConfig(config, "state_field")
	if stateField == "" {
		stateField = "state"
	}
	toState, _ := stringConfig(config, "to")
	if toState == "" {
		return nil, validationError("backend.capability.transition_state_missing_target", "state_field", stateField)
	}
	current := strings.TrimSpace(fmt.Sprint(data[stateField]))
	allowedFrom := stringListAny(config["allowed_from"])
	if len(allowedFrom) > 0 && !containsString(allowedFrom, current) {
		return nil, validationError("backend.capability.state_transition_denied", "state", current, "to", toState)
	}
	return map[string]any{stateField: toState}, nil
}

func applyAdjustNumeric(config map[string]any, data map[string]any) (map[string]any, error) {
	targetField, _ := stringConfig(config, "target_field")
	sourceField, _ := stringConfig(config, "source_field")
	if targetField == "" || sourceField == "" {
		return nil, nil
	}
	multiplier, ok := numericAny(config["multiplier"])
	if !ok {
		multiplier = 1.0
	}
	source, ok := numericAny(data[sourceField])
	if !ok {
		return nil, nil
	}
	current, _ := numericAny(data[targetField])
	return map[string]any{targetField: current + source*multiplier}, nil
}

func applyValidateCondition(config map[string]any, data map[string]any) (map[string]any, error) {
	fieldKey, _ := stringConfig(config, "field")
	if fieldKey == "" {
		return nil, nil
	}
	expectedValues := stringListAny(config["expected_values"])
	if len(expectedValues) == 0 {
		return nil, nil
	}
	actual := strings.TrimSpace(fmt.Sprint(data[fieldKey]))
	if !containsString(expectedValues, actual) {
		code, _ := stringConfig(config, "error_code")
		if code == "" {
			code = "backend.capability.condition_not_met"
		}
		return nil, validationError(code, "field", fieldKey, "value", actual)
	}
	return nil, nil
}
