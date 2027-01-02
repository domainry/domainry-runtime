package policy

import (
	"errors"
	"testing"
)

func TestProjectRulesAreNotRuntimeCapabilities(t *testing.T) {
	data := map[string]any{"stock": 5, "quantity": 1, "price": 100, "base_price": 100, "approval_status": "approved", "is_active": true}
	for _, kind := range []string{"inventory", "promotion", "pricing", "approval", "loyalty"} {
		t.Run(kind, func(t *testing.T) {
			assertValidationCode(t, CapabilityValidateRule(kind, nil, data), "backend.capability.kind_unsupported")
		})
	}
	for _, operation := range []string{"consume_inventory", "calculate_price", "apply_promotion", "unknown"} {
		t.Run(operation, func(t *testing.T) {
			patch, err := CapabilityApplyOperation(operation, map[string]any{"discount_rate": 0.2}, data)
			if patch != nil {
				t.Errorf("runtime created a project-specific patch: %v", patch)
			}
			assertValidationCode(t, err, "backend.capability.kind_unsupported")
		})
	}
}

func TestValidateCapabilityRuleVariants(t *testing.T) {
	tests := []struct {
		name   string
		kind   string
		config map[string]any
		data   map[string]any
		code   string
	}{
		{name: "state denied", kind: "state_machine", config: map[string]any{"state_field": "phase", "allowed_from": []string{"draft"}}, data: map[string]any{"phase": "closed"}, code: "backend.capability.state_transition_denied"},
		{name: "state unrestricted", kind: "state_machine", data: map[string]any{"state": "closed"}},
		{name: "state missing", kind: "state_machine", config: map[string]any{"allowed_from": []string{"draft"}}, data: map[string]any{}},
		{name: "unknown fails closed", kind: "future_capability", code: "backend.capability.kind_unsupported"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := CapabilityValidateRule(test.kind, test.config, test.data)
			assertValidationCode(t, err, test.code)
		})
	}
}

func TestApplyCapabilityOperationVariants(t *testing.T) {
	tests := []struct {
		name      string
		operation string
		config    map[string]any
		data      map[string]any
		wantKey   string
		wantValue float64
		wantText  string
		code      string
	}{
		{name: "transition missing target", operation: "transition_state", code: "backend.capability.transition_state_missing_target"},
		{name: "transition denied", operation: "transition_state", config: map[string]any{"to": "paid", "allowed_from": []string{"draft"}}, data: map[string]any{"state": "closed"}, code: "backend.capability.state_transition_denied"},
		{name: "transition custom", operation: "transition_state", config: map[string]any{"state_field": "phase", "to": "paid", "allowed_from": []any{"draft"}}, data: map[string]any{"phase": "draft"}, wantKey: "phase", wantText: "paid"},
		{name: "transition unrestricted", operation: "transition_state", config: map[string]any{"to": "paid"}, data: map[string]any{"state": "draft"}, wantKey: "state", wantText: "paid"},
		{name: "numeric adjustment missing fields", operation: "adjust_numeric"},
		{name: "numeric adjustment missing source field", operation: "adjust_numeric", config: map[string]any{"target_field": "counter"}},
		{name: "numeric adjustment missing source", operation: "adjust_numeric", config: map[string]any{"target_field": "counter", "source_field": "delta"}},
		{name: "numeric adjustment default multiplier", operation: "adjust_numeric", config: map[string]any{"target_field": "counter", "source_field": "delta"}, data: map[string]any{"delta": 10, "counter": 2}, wantKey: "counter", wantValue: 12},
		{name: "numeric adjustment custom multiplier", operation: "adjust_numeric", config: map[string]any{"target_field": "counter", "source_field": "base", "multiplier": .5}, data: map[string]any{"base": 20, "counter": 1}, wantKey: "counter", wantValue: 11},
		{name: "condition missing field", operation: "validate_condition"},
		{name: "condition no expected", operation: "validate_condition", config: map[string]any{"field": "status"}},
		{name: "condition custom error", operation: "validate_condition", config: map[string]any{"field": "status", "expected_values": []string{"active"}, "error_code": "backend.custom.denied"}, data: map[string]any{"status": "blocked"}, code: "backend.custom.denied"},
		{name: "condition accepted", operation: "validate_condition", config: map[string]any{"field": "status", "expected_values": []any{"active"}}, data: map[string]any{"status": "active"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			patch, err := CapabilityApplyOperation(test.operation, test.config, test.data)
			assertValidationCode(t, err, test.code)
			if test.code != "" || test.wantKey == "" {
				return
			}
			if test.wantText != "" {
				if patch[test.wantKey] != test.wantText {
					t.Fatalf("patch=%#v", patch)
				}
				return
			}
			if patch[test.wantKey] != test.wantValue {
				t.Fatalf("patch=%#v want %s=%v", patch, test.wantKey, test.wantValue)
			}
		})
	}
	for _, operation := range []string{"aggregate_records", "emit_audit", "notify"} {
		patch, err := CapabilityApplyOperation(operation, nil, nil)
		if err != nil || patch != nil {
			t.Fatalf("operation %q patch=%#v err=%v", operation, patch, err)
		}
	}
}

func assertValidationCode(t *testing.T, err error, code string) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		return
	}
	var validation *CapabilityValidationError
	if !errors.As(err, &validation) || validation.Code != code {
		t.Fatalf("error=%v code=%q, want %q", err, validationCodeOf(validation), code)
	}
}

func validationCodeOf(err *CapabilityValidationError) string {
	if err == nil {
		return ""
	}
	return err.Code
}
