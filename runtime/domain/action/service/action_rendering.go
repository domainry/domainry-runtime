package service

import (
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"

	"fmt"
	"strings"
	"time"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func ActionPatch(_ definitionmodel.ActionSchema, object definitionmodel.ObjectSchema, _ recordmodel.Record, data map[string]any, _ principalmodel.Principal) map[string]any {
	return ActionDataPatch(object, data)
}

func ActionDataPatch(object definitionmodel.ObjectSchema, data map[string]any) map[string]any {
	fields := make(map[string]bool, len(object.Fields))
	for _, field := range object.Fields {
		fields[field.Key] = true
	}
	patch := map[string]any{}
	for key, value := range data {
		key = strings.TrimSpace(key)
		if key != "" && key != "expected_version" && key != "expected_updated_at" && fields[key] {
			patch[key] = value
		}
	}
	return patch
}

func ActionPreserveExplicitEmptyPatch(object definitionmodel.ObjectSchema, patch, normalized map[string]any) map[string]any {
	if len(patch) == 0 {
		return normalized
	}
	fields := make(map[string]bool, len(object.Fields))
	for _, field := range object.Fields {
		fields[field.Key] = true
	}
	out := cloneMap(normalized)
	for key, value := range patch {
		key = strings.TrimSpace(key)
		if fields[key] && actionpolicy.ActionRecordValueEmpty(value) {
			out[key] = ""
		}
	}
	return out
}

func ActionRenderRecordData(spec map[string]any, record recordmodel.Record, principal principalmodel.Principal) map[string]any {
	return ActionRenderRecordDataWithInput(spec, record, nil, principal)
}

func ActionRenderRecordDataWithInput(spec map[string]any, record recordmodel.Record, input map[string]any, principal principalmodel.Principal) map[string]any {
	out := map[string]any{}
	for key, value := range spec {
		if key = strings.TrimSpace(key); key != "" {
			out[key] = ActionRenderValueWithInput(value, record, input, principal)
		}
	}
	return out
}

func ActionRenderRelatedRecordData(spec map[string]any, record, source recordmodel.Record, principal principalmodel.Principal) map[string]any {
	out := map[string]any{}
	for key, value := range spec {
		if key = strings.TrimSpace(key); key != "" {
			out[key] = ActionRenderRelatedValue(value, record, source, principal)
		}
	}
	return out
}

func ActionRenderValue(value any, record recordmodel.Record, principal principalmodel.Principal) any {
	return ActionRenderValueWithInput(value, record, nil, principal)
}

func ActionRenderValueWithInput(value any, record recordmodel.Record, input map[string]any, principal principalmodel.Principal) any {
	text, ok := value.(string)
	if !ok {
		return value
	}
	switch {
	case strings.HasPrefix(text, "$input."):
		if input == nil {
			return nil
		}
		return input[strings.TrimPrefix(text, "$input.")]
	case text == "$record.id":
		return record.RecordID
	case text == "$record.created_at":
		return record.CreatedAt
	case text == "$record.updated_at":
		return record.UpdatedAt
	case strings.HasPrefix(text, "$record."):
		return record.Data[strings.TrimPrefix(text, "$record.")]
	case text == "$principal.user_id":
		return principal.UserID
	case text == "$principal.role_key":
		return principal.RoleKey
	case text == "$now":
		return time.Now().UTC().Format(time.RFC3339)
	case text == "$today":
		return time.Now().UTC().Format("2006-01-02")
	default:
		return value
	}
}

func cleanProjectionValue(value any) string {
	result := strings.TrimSpace(fmt.Sprint(value))
	if result == "<nil>" {
		return ""
	}
	return result
}

func ActionRenderRelatedValue(value any, record, source recordmodel.Record, principal principalmodel.Principal) any {
	text, ok := value.(string)
	if !ok {
		return value
	}
	switch {
	case text == "$source.id":
		return source.RecordID
	case text == "$source.created_at":
		return source.CreatedAt
	case text == "$source.updated_at":
		return source.UpdatedAt
	case strings.HasPrefix(text, "$source."):
		return source.Data[strings.TrimPrefix(text, "$source.")]
	default:
		return ActionRenderValue(value, record, principal)
	}
}
