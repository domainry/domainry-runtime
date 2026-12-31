package recordmodel

import (
	"fmt"
	"slices"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const (
	RelatedUnavailableCode = "backend.relation.unavailable"
	RelatedConflictCode    = "backend.policy.related_conflict"
)

// RelatedTargetVersion identifies the exact row authorized during planning.
// It never comes from Handler input or the public record envelope.
type RelatedTargetVersion struct {
	TenantID, Field, Object, ID, UpdatedAt string
	Staged                                 bool
}

func RelationGuards(object definitionmodel.ObjectSchema, field string) []*definitionmodel.RelationGuard {
	var result []*definitionmodel.RelationGuard
	for _, v := range object.Validations {
		if g := v.RelationGuard; g != nil && g.Child == object.Key && g.RelationField == field {
			result = append(result, g)
		}
	}
	return result
}

// RelatedValueAllowed consumes normalized values. Each currency operand
// retains its own scale. A single amount is never a reservation or a total.
func RelatedValueAllowed(g definitionmodel.RelationGuard, value, target any) bool {
	if g.Target.Type == "select" {
		state, ok := target.(string)
		return ok && slices.Contains(g.AllowedValues, state)
	}
	cmp, err := CompareNormalizedNumbers(fmt.Sprint(value), fmt.Sprint(target))
	return err == nil && cmp <= 0
}
