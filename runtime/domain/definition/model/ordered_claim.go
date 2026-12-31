package definitionmodel

import (
	"slices"
	"strings"
)

// OrderedClaim binds one object Action to one queue. Omit both queue fields
// when the object itself represents the entire queue.
type OrderedClaim struct {
	QueueField       string
	QueueValue       string
	StatusField      string
	EligibleStatuses []string
	ClaimedStatus    string
	PriorityField    string
	SequenceField    string
	ClaimedByField   string
}

func (c OrderedClaim) Valid() bool {
	valid := func(s string) bool { return s != "" && s == strings.TrimSpace(s) }
	if !valid(c.ClaimedStatus) || c.ClaimedStatus == "deleted" || len(c.EligibleStatuses) == 0 {
		return false
	}
	if c.QueueField == "" && c.QueueValue != "" || c.QueueField != "" && !valid(c.QueueValue) {
		return false
	}
	seen := map[string]bool{"version": true}
	for _, key := range c.Fields() {
		if !valid(key) || seen[key] {
			return false
		}
		seen[key] = true
	}
	states := map[string]bool{c.ClaimedStatus: true, "deleted": true}
	for _, status := range c.EligibleStatuses {
		if !valid(status) || states[status] {
			return false
		}
		states[status] = true
	}
	return true
}

func (c OrderedClaim) Fields() []string {
	fields := []string{c.StatusField, c.PriorityField, c.SequenceField, c.ClaimedByField}
	if c.QueueField != "" {
		fields = append(fields, c.QueueField)
	}
	return fields
}

func (c OrderedClaim) AllowsTransition(field, from, to string) bool {
	return field == c.StatusField && c.ClaimedStatus == to && slices.Contains(c.EligibleStatuses, from)
}
