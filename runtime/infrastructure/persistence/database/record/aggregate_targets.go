package record

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

type aggregateTarget struct {
	rule     *definitionmodel.AggregateLimit
	parentID string
}

type aggregateTargetKey struct{ ruleKey, parentID string }
type aggregateLink struct{ object, field, record string }

// A single transaction has one tenant and can touch the same parent or move
// the same child more than once. Only the original link needs a database read.
type aggregateTargets struct {
	checks    map[aggregateTargetKey]aggregateTarget
	originals map[aggregateLink]string
}

func (set *aggregateTargets) include(rule *definitionmodel.AggregateLimit, id string) {
	if set.checks == nil {
		set.checks = make(map[aggregateTargetKey]aggregateTarget)
	}
	set.checks[aggregateTargetKey{rule.Key, id}] = aggregateTarget{rule: rule, parentID: id}
}

func (set aggregateTargets) ordered() []aggregateTarget {
	if len(set.checks) == 0 {
		return nil
	}
	ordered := slices.Collect(maps.Values(set.checks))
	slices.SortFunc(ordered, func(a, b aggregateTarget) int {
		return cmp.Or(cmp.Compare(a.rule.Parent, b.rule.Parent), cmp.Compare(a.parentID, b.parentID), cmp.Compare(a.rule.Key, b.rule.Key))
	})
	return ordered
}

func (r RecordStore) collectAggregateTargets(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit, set *aggregateTargets) error {
	for _, validation := range commit.Object.Validations {
		if validation.Type != definitionmodel.RelatedAggregateValidation {
			continue
		}
		rule := validation.AggregateLimit
		if rule == nil || rule.Key == "" || rule.Parent == rule.Child || rule.RelationField == "" || rule.Limit.Key == "" {
			return fmt.Errorf("incomplete aggregate definition %s", validation.Key)
		}
		id := commit.Record.RecordID
		op := strings.TrimSpace(commit.Operation)
		if op == "delete" && commit.RecordID != "" {
			id = commit.RecordID
		}
		if id == "" {
			return fmt.Errorf("missing aggregate mutation record ID")
		}
		switch commit.Object.Key {
		case rule.Parent:
			set.include(rule, id)
		case rule.Child:
			if op != "create" {
				link := aggregateLink{rule.Child, rule.RelationField, id}
				old, ok := set.originals[link]
				if !ok {
					var err error
					old, err = r.originalAggregateParent(ctx, tx, tenantID, link)
					if err != nil {
						return err
					}
					if set.originals == nil {
						set.originals = make(map[aggregateLink]string)
					}
					set.originals[link] = old
				}
				if old != "" {
					set.include(rule, old)
				}
			}
			if op == "delete" {
				continue
			}
			value, present := commit.Record.Data[rule.RelationField]
			if !present && op == "update" {
				continue
			}
			parentID, ok := value.(string)
			if !ok || strings.TrimSpace(parentID) == "" {
				return fmt.Errorf("missing aggregate relation for %s", rule.Key)
			}
			set.include(rule, parentID)
		default:
			return fmt.Errorf("aggregate %s on unrelated object", rule.Key)
		}
	}
	return nil
}

func (r RecordStore) originalAggregateParent(ctx context.Context, tx TransactionExecutor, tenantID string, link aggregateLink) (string, error) {
	statement, args, err := query.NewTenantSelectBuilder(r.store.SQLRenderer, link.object, tenantID).
		Columns(link.field).Where(query.Equal(recordBusinessIDColumn(link.object), link.record)).Limit(1).Build()
	if err != nil {
		return "", err
	}
	var parent string
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	} // created earlier in this batch or rejected by the write predicate
	if err != nil {
		return "", fmt.Errorf("load original aggregate parent: %w", err)
	}
	return parent, nil
}
