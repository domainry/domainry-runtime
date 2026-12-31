package definitionmodel

import "slices"

const RelatedAggregateValidation = "related_aggregate"

// AggregateLimit is compiled on both ends of a project relation. Each side can
// enforce the same rule without accessing a mutable global schema registry.
type AggregateLimit struct {
	Key              string          `json:"key"`
	Child            string          `json:"child"`
	Parent           string          `json:"parent"`
	RelationField    string          `json:"relation_field"`
	Aggregate        string          `json:"aggregate"`
	Value            RelationOperand `json:"value"`
	Limit            RelationOperand `json:"limit"`
	StatusField      string          `json:"status_field,omitempty"`
	IncludedStatuses []string        `json:"included_statuses,omitempty"`
}

// RelationOperand retains the operand's own storage representation. Currency
// precision and scale can differ even when both amounts have the same unit.
type RelationOperand struct {
	Key       string `json:"key"`
	Type      string `json:"type"`
	Unit      string `json:"unit,omitempty"`
	Precision int    `json:"precision,omitempty"`
	Scale     int32  `json:"scale,omitempty"`
}

func (a *AggregateLimit) Clone() *AggregateLimit {
	if a == nil {
		return nil
	}
	copy := *a
	copy.IncludedStatuses = slices.Clone(a.IncludedStatuses)
	return &copy
}
