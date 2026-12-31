package definitionmodel

import "slices"

const (
	RelatedStateValidation = "related_state"
	RelatedLimitValidation = "related_limit"
)

// RelationGuard is a single implication over a direct relation. Both endpoints
// carry it, so disabling a parent cannot evade the rule enforced on a child.
type RelationGuard struct {
	Key              string          `json:"key"`
	Child            string          `json:"child"`
	Parent           string          `json:"parent"`
	RelationField    string          `json:"relation_field"`
	StatusField      string          `json:"status_field,omitempty"`
	IncludedStatuses []string        `json:"included_statuses,omitempty"`
	Target           RelationOperand `json:"target"`
	AllowedValues    []string        `json:"allowed_values,omitempty"`
	Value            RelationOperand `json:"value"`
}

func (g *RelationGuard) Clone() *RelationGuard {
	if g == nil {
		return nil
	}
	copy := *g
	copy.IncludedStatuses = slices.Clone(g.IncludedStatuses)
	copy.AllowedValues = slices.Clone(g.AllowedValues)
	return &copy
}

func (g RelationGuard) Includes(data map[string]any) bool {
	if g.StatusField == "" {
		return true
	}
	status, ok := data[g.StatusField].(string)
	return !ok || slices.Contains(g.IncludedStatuses, status)
}

func (v ValidationSchema) IsRelationGuard() bool {
	return v.Type == RelatedStateValidation || v.Type == RelatedLimitValidation
}

// CrossRecordConstraint requires a canonical batch and an engine capable
// of serializing invariant checks, including an empty child set.
func (v ValidationSchema) CrossRecordConstraint() bool {
	return v.Type == RelatedAggregateValidation || v.IsRelationGuard()
}
