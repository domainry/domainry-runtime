package recordmodel

import (
	"fmt"
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// StateChange identifies the one edge selected for an automation trigger.
// Both endpoints must be read from the same field on the same record.
type StateChange struct {
	Field, From, To string
}

func RecordStateChange(object definitionmodel.ObjectSchema, before, next map[string]any) StateChange {
	if field := object.TransitionField(); field != "" {
		return stateChange(field, before, next)
	}
	for _, field := range []string{"status", "state", "current_stage", "stage"} {
		if change := stateChange(field, before, next); change.Field != "" {
			return change
		}
	}
	return StateChange{}
}

func stateChange(key string, before, next map[string]any) StateChange {
	old, present := before[key]
	if !present {
		return StateChange{}
	}
	text := func(v any) string {
		if v == nil {
			return ""
		}
		return strings.TrimSpace(fmt.Sprint(v))
	}
	from, to := text(old), text(next[key])
	if from == to {
		return StateChange{}
	}
	return StateChange{Field: key, From: from, To: to}
}

func (c StateChange) Matches(from, to string) bool {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	return c.Field != "" && (from == "" || from == c.From) && (to == "" || to == c.To)
}
