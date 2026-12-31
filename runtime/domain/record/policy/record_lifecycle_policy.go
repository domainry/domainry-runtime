package policy

import (
	"fmt"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordcontract "github.com/domainry/domainry-runtime/runtime/domain/record/contract"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func RecordAutomationTransitionCandidate(object definitionmodel.ObjectSchema, before, candidate map[string]any) bool {
	return recordmodel.RecordStateChange(object, before, candidate).Field != ""
}

func RecordValidateRuntimeOwnedCRUD(object definitionmodel.ObjectSchema, operation string) error {
	if object.LedgerPolicy != nil {
		return lifecycleError(apperror.KindForbidden, "backend.ledger.action_required", "object", object.Key, "operation", operation)
	}
	if !boolFromAny(object.Config["record_timer_runtime"]) {
		return nil
	}
	return lifecycleError(apperror.KindForbidden, "backend.record_timer.runtime_api_required", "object", object.Key, "operation", operation)
}

func RecordUsesSoftDelete(object definitionmodel.ObjectSchema) bool {
	return recordLifecycleFieldExists(object, "status") && recordLifecycleFieldExists(object, "deleted_at") && recordLifecycleFieldExists(object, "deleted_by")
}

func RecordLifecycleMode(object definitionmodel.ObjectSchema) string {
	if object.LifecyclePolicy == nil || strings.TrimSpace(object.LifecyclePolicy.Mode) == "" {
		return definitionmodel.ObjectLifecycleMutable
	}
	return strings.TrimSpace(object.LifecyclePolicy.Mode)
}

func RecordRequiresSoftDelete(object definitionmodel.ObjectSchema) bool {
	return RecordLifecycleMode(object) == definitionmodel.ObjectLifecycleSoftDeleteOnly
}

// RecordValidateLifecycleMutation applies the same object lifecycle contract
// to every caller of the canonical mutation planner.
func RecordValidateLifecycleMutation(object definitionmodel.ObjectSchema, operation string, before map[string]any) error {
	if object.LedgerPolicy != nil {
		return lifecycleError(apperror.KindForbidden, "backend.ledger.action_required", "object", object.Key, "operation", operation)
	}
	operation = strings.TrimSpace(operation)
	switch RecordLifecycleMode(object) {
	case definitionmodel.ObjectLifecycleMutable, definitionmodel.ObjectLifecycleSoftDeleteOnly:
		return nil
	case definitionmodel.ObjectLifecycleAppendOnly:
		if operation != "create" {
			return lifecycleError(apperror.KindConflict, "backend.record.lifecycle_append_only", "object", object.Key, "operation", operation)
		}
	case definitionmodel.ObjectLifecycleImmutableAfterState:
		if operation == "create" {
			return nil
		}
		stateField := strings.TrimSpace(object.LifecyclePolicy.StateField)
		current := strings.TrimSpace(fmt.Sprint(before[stateField]))
		for _, immutable := range object.LifecyclePolicy.ImmutableStates {
			if current == strings.TrimSpace(immutable) {
				return lifecycleError(apperror.KindConflict, "backend.record.lifecycle_state_immutable", "object", object.Key, "operation", operation, "state_field", stateField, "state", current)
			}
		}
	}
	return nil
}

// RecordValidateLifecycleStatus protects soft deletion and restoration on the
// complete candidate, independently of any project-supplied state machine.
func RecordValidateLifecycleStatus(object definitionmodel.ObjectSchema, change recordmodel.PolicyChange) error {
	if !RecordRequiresSoftDelete(object) {
		return nil
	}
	before, next := change.Before, change.Candidate.Data
	switch change.Operation {
	case "create", "update":
		if before["status"] == "deleted" || next["status"] == "deleted" || !recordcontract.RecordIsEmptyValue(next["deleted_at"]) || !recordcontract.RecordIsEmptyValue(next["deleted_by"]) {
			return lifecycleError(apperror.KindForbidden, "backend.policy.lifecycle_operation_required", "field", "status")
		}
	case "restore":
		if before["status"] != "deleted" || next["status"] != object.LifecyclePolicy.RestoreTarget() {
			return lifecycleError(apperror.KindForbidden, "backend.policy.restore_status_invalid", "field", "status")
		}
	}
	return nil
}

func RecordRestoreStatus(object definitionmodel.ObjectSchema) string {
	if RecordRequiresSoftDelete(object) {
		return object.LifecyclePolicy.RestoreTarget()
	}
	for _, value := range []any{object.Config["restore_status"], object.Config["active_status"]} {
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return "active"
}

func RecordRelationDeletePolicy(field definitionmodel.FieldSchema) string {
	policy := strings.TrimSpace(fmt.Sprint(field.Config["on_delete"]))
	if policy == "" || policy == "<nil>" {
		return "restrict"
	}
	return policy
}

func lifecycleError(kind apperror.ErrorKind, code string, params ...string) error {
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

func boolFromAny(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

func recordLifecycleFieldExists(object definitionmodel.ObjectSchema, key string) bool {
	for _, field := range object.Fields {
		if field.Key == key {
			return true
		}
	}
	return false
}
