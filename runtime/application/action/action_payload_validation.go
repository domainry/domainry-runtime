package action

import (
	"errors"
	"strings"

	apperror "github.com/domainry/domainry-foundation/apperror"
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	actionvalidation "github.com/domainry/domainry-runtime/runtime/domain/action/validation"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordpolicy "github.com/domainry/domainry-runtime/runtime/domain/record/policy"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// ActionNormalizePayload coordinates Action's payload contract with Record's
// generic normalization and validation policies.
func ActionNormalizePayload(action definitionmodel.ActionSchema, data map[string]any) (map[string]any, error) {
	if action.UsesRevisionToken() {
		if value, exists := data["expected_version"]; exists {
			if _, exact := transactionmodel.ParseRecordVersion(value); !exact {
				return nil, actionPayloadBadRequest("backend.validation.integer", nil, "field", "expected_version", "object", action.Key)
			}
		}
	}
	return normalizeActionInputs(action, data, action.InvocationFields())
}

func normalizeActionInputs(action definitionmodel.ActionSchema, data map[string]any, fields []definitionmodel.ActionPayloadField) (map[string]any, error) {
	payload := actionCloneMap(data)
	if payload == nil {
		payload = map[string]any{}
	}
	// Business Handler inputs are always projections. A nil field list
	// means the Handler receives {}, not permission to accept arbitrary data.
	// Untyped system operations still own their dynamic record input.
	if !action.HasInputContract() {
		actionApplyPayloadDefaults(action.Defaults, payload, nil)
		return payload, nil
	}
	action.PayloadFields = fields
	schema, _ := actionvalidation.ActionPayloadObject(action)
	declared := make(map[string]bool, len(schema.Fields))
	for _, field := range schema.Fields {
		declared[field.Key] = true
	}
	for key := range payload {
		if !declared[key] {
			return nil, actionPayloadBadRequest("backend.validation.unknown_field", nil, "field", key, "field_key", key, "object", action.Key)
		}
	}
	if err := actionvalidation.ActionValidatePayloadInputTypes(action, payload); err != nil {
		return nil, actionPayloadBadRequestFromError(err)
	}
	actionApplyPayloadDefaults(action.Defaults, payload, declared)
	recordpolicy.RecordApplyFieldDefaults(schema, payload)
	if definitionmodel.ActionPayloadFieldIsStructured(action) {
		normalized, err := actionvalidation.ActionNormalizeStructuredPayload(action, payload)
		if err != nil {
			return nil, actionPayloadBadRequestFromError(err)
		}
		return normalized, nil
	}
	normalized, err := recordvalidation.RecordNormalizeData(schema, payload, false)
	if err != nil {
		return nil, actionPayloadBadRequestFromError(err)
	}
	if err := recordvalidation.RecordValidateData(schema, normalized, false); err != nil {
		return nil, actionPayloadBadRequestFromError(err)
	}
	return normalized, nil
}

func actionApplyPayloadDefaults(defaults, payload map[string]any, declared map[string]bool) {
	for key, value := range defaults {
		key = strings.TrimSpace(key)
		if key == "" || (declared != nil && !declared[key]) {
			continue
		}
		if actionpolicy.ActionRecordValueEmpty(payload[key]) {
			payload[key] = value
		}
	}
}

func actionPayloadBadRequestFromError(err error) error {
	var appErr *apperror.AppError
	if errors.As(err, &appErr) {
		return err
	}
	var coded interface {
		ErrorCode() string
		ErrorParams() map[string]string
	}
	if errors.As(err, &coded) && strings.TrimSpace(coded.ErrorCode()) != "" {
		return &apperror.AppError{Kind: apperror.KindBadRequest, Code: coded.ErrorCode(), Params: coded.ErrorParams(), Err: err}
	}
	return actionPayloadBadRequest("backend.bad_request", err)
}

func actionPayloadBadRequest(code string, err error, params ...string) error {
	values := map[string]string{}
	for index := 0; index+1 < len(params); index += 2 {
		if key := strings.TrimSpace(params[index]); key != "" {
			values[key] = params[index+1]
		}
	}
	if len(values) == 0 {
		values = nil
	}
	return &apperror.AppError{Kind: apperror.KindBadRequest, Code: code, Params: apperror.SanitizeParams(values), Err: err}
}

func actionCloneMap(value map[string]any) map[string]any {
	if value == nil {
		return nil
	}
	out := make(map[string]any, len(value))
	for key, item := range value {
		out[key] = item
	}
	return out
}
