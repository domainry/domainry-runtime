package policy

import (
	"fmt"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

func ActionName(action definitionmodel.ActionSchema) string {
	_, name := definitionmodel.ActionPermissionSubject(action)
	return name
}

func ActionSplitPermission(value string) (string, string) {
	parts := strings.Split(strings.TrimSpace(value), ".")
	if len(parts) < 2 {
		return "", strings.TrimSpace(value)
	}
	return strings.TrimSpace(parts[len(parts)-2]), strings.TrimSpace(parts[len(parts)-1])
}

func ActionFirstPresent(data map[string]any, keys ...string) (any, bool) {
	if data == nil {
		return nil, false
	}
	for _, key := range keys {
		if value, ok := data[key]; ok {
			return value, true
		}
	}
	return nil, false
}

func ActionFirstString(data map[string]any, keys ...string) string {
	value, ok := ActionFirstPresent(data, keys...)
	if !ok || actionIsEmptyValue(value) {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}

func ActionSplitCSV(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" || value == "<nil>" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
