package validation

import (
	"reflect"
	"regexp"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func RecordValidateStateMachinePolicies(object definitionmodel.ObjectSchema, before, next map[string]any, principal principalmodel.Principal) error {
	if before == nil {
		return nil
	}
	for _, validation := range object.Validations {
		if strings.TrimSpace(validation.Type) != "state_machine" || !validationBlocks(validation) {
			continue
		}
		if err := RecordValidateStateMachineEffectContract(validation); err != nil {
			return err
		}
		fieldKey := RecordStateField(validation)
		if fieldKey == "" {
			continue
		}
		from := policyConfigString(before[fieldKey])
		to := policyConfigString(next[fieldKey])
		if from == "" || to == "" || from == to {
			continue
		}
		transition, allowed := RecordStateMachineTransition(validation, from, to)
		if !allowed {
			return stateMachineError(apperror.KindBadRequest, messageCode(validation.Message, "backend.transition.invalid_transition"), "field", fieldKey, "from", from, "to", to)
		}
		if err := validateTransitionInvariants(object, transition, before, next); err != nil {
			return err
		}
		if err := validateStructuredTransition(transition, next, principal); err != nil {
			return err
		}
	}
	return nil
}

// RecordValidateStateMachineEffectContract permits only self patches that are
// lowered into the parent MutationPlan. Cross-object writes and orchestration
// must be expressed by a published Business Action.
func RecordValidateStateMachineEffectContract(validation definitionmodel.ValidationSchema) error {
	for _, transition := range policyMapSlice(validation.Config["transitions"]) {
		for _, key := range []string{"patch", "self_patch"} {
			if value, exists := transition[key]; exists {
				if _, ok := value.(map[string]any); !ok {
					return stateMachineError(apperror.KindBadRequest, "backend.transition.self_patch_invalid", "field", key)
				}
			}
		}
		for _, effect := range RecordTransitionEffects(transition) {
			mapped, ok := effect.(map[string]any)
			if !ok {
				return stateMachineError(apperror.KindBadRequest, "backend.transition.effect_requires_action")
			}
			effectType := strings.TrimSpace(policyConfigString(mapped["type"]))
			if effectType == "" {
				effectType = strings.TrimSpace(policyConfigString(mapped["kind"]))
			}
			switch effectType {
			case "patch_self", "update_self", "set_fields":
			default:
				return stateMachineError(apperror.KindBadRequest, "backend.transition.effect_requires_action", "effect", effectType)
			}
		}
	}
	return nil
}

var patchReference = regexp.MustCompile(`^\$[a-zA-Z_][a-zA-Z0-9_]*\.`)

// RecordValidateSelfPatchReferences checks all patch forms before mutating
// the candidate. The reducer only has the current record, principal and clock.
func RecordValidateSelfPatchReferences(object definitionmodel.ObjectSchema, transition map[string]any) error {
	check := func(field string, value any) error {
		// Never coalesce two distinct keys into the same target while rendering.
		target, exists := findFieldSchema(object, field)
		if !exists || field == "" || strings.TrimSpace(field) != field {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.self_patch_invalid", "field", field)
		}
		if target.GeneratedCode.Enabled() {
			return validationError(GeneratedCodeReadOnly, "field", field)
		}
		text, ok := value.(string)
		if !ok || !patchReference.MatchString(text) {
			return nil
		}
		switch text {
		case "$principal.user_id", "$principal.role_key", "$record.id", "$record.created_at", "$record.updated_at":
			return nil
		}
		if key, found := strings.CutPrefix(text, "$record."); found {
			if _, exists := findFieldSchema(object, key); exists {
				return nil
			}
		}
		return stateMachineError(apperror.KindBadRequest, "backend.transition.self_patch_invalid", "field", field)
	}
	checkMap := func(patch map[string]any) error {
		for field, value := range patch {
			if err := check(field, value); err != nil {
				return err
			}
		}
		return nil
	}
	for _, key := range []string{"patch", "self_patch"} {
		patch, _ := transition[key].(map[string]any)
		if err := checkMap(patch); err != nil {
			return err
		}
	}
	for _, raw := range RecordTransitionEffects(transition) {
		effect, _ := raw.(map[string]any)
		patch, isMap := effect["patch"].(map[string]any)
		field, hasField := effect["field"].(string)
		if _, specified := effect["patch"]; specified && (!isMap || hasField) {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.self_patch_invalid", "field", "patch")
		}
		if len(patch) > 0 {
			if err := checkMap(patch); err != nil {
				return err
			}
		} else if err := check(field, effect["value"]); err != nil {
			return err
		}
	}
	return nil
}

func RecordTransitionEffects(transition map[string]any) []any {
	if len(transition) == 0 {
		return nil
	}
	if raw, ok := transition["effects"].([]any); ok {
		return append([]any(nil), raw...)
	}
	if raw, ok := transition["effects"].([]string); ok {
		out := make([]any, 0, len(raw))
		for _, item := range raw {
			out = append(out, item)
		}
		return out
	}
	if raw, ok := transition["effect"].(map[string]any); ok {
		return []any{raw}
	}
	return nil
}

func RecordStateMachineTransition(validation definitionmodel.ValidationSchema, from, to string) (map[string]any, bool) {
	for _, transition := range policyMapSlice(validation.Config["transitions"]) {
		if transitionEndpointMatches(transition["from"], from) && transitionEndpointMatches(transition["to"], to) {
			return transition, true
		}
	}
	return nil, false
}

func validateStructuredTransition(transition map[string]any, next map[string]any, principal principalmodel.Principal) error {
	for _, requiredField := range transitionRequiredFields(transition) {
		requiredField = strings.TrimSpace(requiredField)
		if requiredField != "" && RecordIsEmptyValue(next[requiredField]) {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.required_field", "field", requiredField)
		}
	}
	permission := transitionRequiredPermission(transition)
	if permission == "" {
		return nil
	}
	objectKey, action := recordSplitPermission(permission)
	if objectKey == "" || action == "" {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.invalid_permission", "permission", permission)
	}
	if !principal.Allows(objectKey, action) {
		return stateMachineError(apperror.KindForbidden, "backend.transition.permission_required", "permission", permission)
	}
	return nil
}

func transitionRequiredFields(transition map[string]any) []string {
	fields := stringListAny(transition["required_fields"])
	if len(fields) == 0 {
		fields = stringListAny(transition["require_fields"])
	}
	return fields
}

func transitionRequiredPermission(transition map[string]any) string {
	permission := policyConfigString(transition["required_permission"])
	if permission == "" {
		permission = policyConfigString(transition["require_permission"])
	}
	return permission
}

func transitionEndpointMatches(value any, current string) bool {
	for _, item := range stringListAny(value) {
		item = strings.TrimSpace(item)
		if item == "*" || item == current {
			return true
		}
	}
	text := policyConfigString(value)
	return text == "*" || text == current
}

func validationBlocks(validation definitionmodel.ValidationSchema) bool {
	severity := strings.ToLower(strings.TrimSpace(validation.Severity))
	return severity != "warning" && severity != "info"
}

func messageCode(message, fallback string) string {
	message = strings.TrimSpace(message)
	if strings.Contains(message, ".") && !strings.ContainsAny(message, " \t\n\r") {
		return message
	}
	return fallback
}

func RecordMessageCode(message, fallback string) string {
	return messageCode(message, fallback)
}

func stateMachineError(kind apperror.ErrorKind, code string, params ...string) error {
	values := map[string]string{}
	for index := 0; index+1 < len(params); index += 2 {
		if key := strings.TrimSpace(params[index]); key != "" {
			values[key] = params[index+1]
		}
	}
	if len(values) == 0 {
		values = nil
	}
	return &apperror.AppError{Kind: kind, Code: code, Params: values}
}

// A lock on the previous status cannot protect fields in the very request
// entering that status. An edge can explicitly require them to remain unchanged.
func validateTransitionInvariants(object definitionmodel.ObjectSchema, transition, before, next map[string]any) error {
	raw, present := transition["unchanged_fields"]
	if !present {
		return nil
	}
	fields, err := jsonStringArray(raw)
	if err != nil || len(fields) == 0 {
		return stateMachineError(apperror.KindBadRequest, "backend.transition.unchanged_fields_invalid")
	}
	for _, key := range fields {
		field, ok := findFieldSchema(object, strings.TrimSpace(key))
		if !ok {
			return stateMachineError(apperror.KindBadRequest, "backend.transition.unchanged_fields_invalid", "field", key)
		}
		if !sameProtectedValue(field, before[field.Key], next[field.Key]) {
			return stateMachineError(apperror.KindForbidden, "backend.transition.field_changed", "field", field.Key)
		}
	}
	return nil
}

// Preserve code points, int64 values and fixed-point amounts across the
// storage/application boundary. Numeric-looking text is still text.
func sameProtectedValue(field definitionmodel.FieldSchema, before, next any) bool {
	oldValue, err := RecordNormalizeFieldValue(field, before)
	if err != nil {
		return false
	}
	newValue, err := RecordNormalizeFieldValue(field, next)
	return err == nil && reflect.DeepEqual(oldValue, newValue)
}

// RecordStateField resolves the same state column for authorization, validation and effects.
func RecordStateField(rule definitionmodel.ValidationSchema) string {
	return recordValueOrDefault(policyConfigString(rule.Config["state_field"]), strings.TrimSpace(rule.FieldKey))
}
