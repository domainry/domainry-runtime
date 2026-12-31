package appschema

import (
	"context"
	"errors"
	"fmt"
	"strings"

	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

// Install replacement indexes first. A new predicate can cover conflicting
// data. Dropping the installed constraint before probing it would leave the
// old model hash valid but its database invariant absent on the next start.
func (s ApplicationSchemaStore) reconcileConditionalIndexes(ctx context.Context, table string, policies []recordvalidation.RecordConditionalUniquePolicy, indexes map[string]bool) error {
	desired := make(map[string]bool, len(policies))
	var created []string
	for _, policy := range policies {
		name := s.conditionalUniqueIndexName(table, policy)
		desired[name] = true
		if indexes[name] {
			continue
		}
		if err := s.createConditionalUniqueIndexWithSnapshot(ctx, table, name, policy, indexes); err != nil {
			failure := fmt.Errorf("create conditional unique index %s: %w", name, err)
			for _, added := range created {
				if cleanupErr := s.dropManagedIndex(ctx, table, added); cleanupErr != nil {
					failure = errors.Join(failure, fmt.Errorf("remove new conditional index %s: %w", added, cleanupErr))
				} else {
					delete(indexes, added)
				}
			}
			return failure
		}
		indexes[name] = true
		created = append(created, name)
	}
	for existing := range indexes {
		if !strings.HasPrefix(existing, "uidx_conditional_") || desired[existing] {
			continue
		}
		if err := s.dropManagedIndex(ctx, table, existing); err != nil {
			return err
		}
		delete(indexes, existing)
	}
	return nil
}
