package validation

import (
	"strings"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

// RecordSetMutationBlocker identifies invariants that require the complete set
// of before/after rows. A shared SQL patch cannot represent that evidence.
func RecordSetMutationBlocker(object definitionmodel.ObjectSchema) (definitionmodel.ValidationSchema, bool) {
	if object.HasRecordRetention() {
		return definitionmodel.ValidationSchema{Key: "lifecycle_policy.retention"}, true
	}
	for _, rule := range object.Validations {
		if rule.CrossRecordConstraint() || strings.TrimSpace(rule.Type) == "related_aggregate_invariant" || strings.TrimSpace(rule.Type) == "temporal_exclusion" {
			return rule, true
		}
	}
	return definitionmodel.ValidationSchema{}, false
}

const SetMutationUnsupportedCode = "backend.action.conditional_update_many_invariant_unsupported"
