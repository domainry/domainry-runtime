package recordmodel

// PolicyChange retains ownership and record identity for scoped checks.
// Before is nil on creation. ActionKey comes from the trusted invocation.
type PolicyChange struct {
	Before    map[string]any
	Candidate Record
	Operation string
	ActionKey string
	// TranslationFields includes removals, even when the base value is unchanged.
	TranslationFields map[string]bool
}

func (change PolicyChange) WithTranslations(values []RecordLocalizedValueMutation) PolicyChange {
	if len(values) > 0 {
		change.TranslationFields = make(map[string]bool, len(values))
		for _, v := range values {
			change.TranslationFields[v.FieldKey] = true
		}
	}
	return change
}

// PolicyChange makes a candidate without changing the persisted record.
func (record Record) PolicyChange(operation string, before, next map[string]any) PolicyChange {
	record.Data = next
	return PolicyChange{Operation: operation, Before: before, Candidate: record}
}
