package definitionmodel

import "strings"

// HasRevisionField checks the storage type before the field can be used in
// an integer compare-and-set. A display label such as a document version is
// independent of the record's concurrency token.
func (o ObjectSchema) HasRevisionField(key string) bool {
	for _, field := range o.Fields {
		if field.Key == key && field.DisabledAt == "" {
			return field.Type == "integer"
		}
	}
	return false
}

// UsesRevisionToken distinguishes the action's expected_version input from
// an independent direct record update on the conventional version column.
func (a ActionSchema) UsesRevisionToken() bool {
	field := strings.TrimSpace(a.ConcurrencyField)
	return a.OptimisticConcurrency && field != "" && field != "updated_at"
}

// ConcurrencyInput belongs to the invocation, even when the Handler does
// not request a copy of the token in its business input.
func (a ActionSchema) ConcurrencyInput() (ActionPayloadField, bool) {
	if !a.OptimisticConcurrency {
		return ActionPayloadField{}, false
	}
	if a.UsesRevisionToken() {
		return ActionPayloadField{Key: "expected_version", Type: "integer", Required: true,
			Description: "Use the current value of the published concurrency_field on the target record."}, true
	}
	return ActionPayloadField{Key: "expected_updated_at", Type: "text", Required: true,
		Description: "Use the version returned by get_record or query_records for this target."}, true
}

// HasInputContract distinguishes dynamic system operations from typed
// Handlers, including those with no business input.
func (a ActionSchema) HasInputContract() bool {
	return a.PayloadFields != nil || a.InputType != ""
}

// InvocationFields is the caller-facing contract. Keep PayloadFields intact
// for the projection into project code.
func (a ActionSchema) InvocationFields() []ActionPayloadField {
	fields := append([]ActionPayloadField{}, a.PayloadFields...)
	token, enabled := a.ConcurrencyInput()
	if !enabled {
		return fields
	}
	for i := range fields {
		if strings.TrimSpace(fields[i].Key) == token.Key {
			fields[i].Required = true
			return fields
		}
	}
	return append(fields, token)
}

// RevisionField returns the selected business field, or an empty name for
// the system updated_at token. Disabled optimistic checks cannot bind a field.
func (a ActionSchema) RevisionField(o ObjectSchema) (string, bool) {
	key := strings.TrimSpace(a.ConcurrencyField)
	if !a.OptimisticConcurrency {
		return "", key == ""
	}
	if !a.UsesRevisionToken() {
		return "", true
	}
	return key, o.HasRevisionField(key)
}
