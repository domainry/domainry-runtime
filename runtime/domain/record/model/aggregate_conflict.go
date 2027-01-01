package recordmodel

import (
	"regexp"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

const AggregateConflictCode = "backend.policy.related_aggregate_invariant"

var aggregatePolicyKey = regexp.MustCompile(`^([a-z][a-z0-9_]*)\.` + definitionmodel.RelatedAggregateValidation + `\.[a-z][a-z0-9_]*$`)

// AggregateConflictParams exposes only the compiled rule identity. A parent
// change can violate a rule on a child the caller has no permission to read.
func AggregateConflictParams(code, key string) map[string]string {
	if code != AggregateConflictCode {
		return nil
	}
	match := aggregatePolicyKey.FindStringSubmatch(key)
	if match == nil {
		return nil
	}
	return map[string]string{"object": match[1], "policy": key}
}
