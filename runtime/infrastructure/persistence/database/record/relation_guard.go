package record

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/domainry/domainry-foundation/mutation"
	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// One owner transaction, one tenant. A repeated child, multiple guards or a
// batch import can share a version read and one final check per rule/parent.
type relationChecks struct {
	repo      RecordStore
	persisted map[relationTarget]string
	staged    map[relationTarget]string
	seen      map[guardTarget]bool
	checks    []guardCheck
}

type guardTarget struct{ rule, id string }
type guardCheck struct {
	guard *definitionmodel.RelationGuard
	id    string
}

func relatedConflict() error {
	return mutation.PolicyConflict(recordmodel.RelatedConflictCode, "", "", "")
}

func (c *relationChecks) prepare(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit) error {
	for _, v := range commit.Object.Validations {
		if !v.IsRelationGuard() {
			continue
		}
		g := v.RelationGuard
		if g == nil || g.Key == "" || g.Child == g.Parent || g.RelationField == "" || g.Target.Key == "" {
			return fmt.Errorf("incomplete relation guard %s", v.Key)
		}
		var id string
		switch commit.Object.Key {
		case g.Parent:
			id = commit.Record.RecordID
			if id == "" {
				id = commit.RecordID
			}
			if c.staged == nil {
				c.staged = make(map[relationTarget]string)
			}
			key := relationTarget{g.Parent, id}
			if deletesRelationTarget(commit) {
				delete(c.staged, key)
				continue // handled by the separate final referential integrity check
			}
			c.staged[key] = commit.Record.UpdatedAt
		case g.Child:
			if deletesRelationTarget(commit) {
				continue
			}
			id, _ = commit.Record.Data[g.RelationField].(string)
			i := slices.IndexFunc(commit.RelatedVersions, func(p recordmodel.RelatedTargetVersion) bool {
				return p.TenantID == tenantID && p.Field == g.RelationField && p.Object == g.Parent && p.ID == id
			})
			if i < 0 || id == "" {
				return relatedConflict()
			}
			if err := c.checkVersion(ctx, tx, commit.RelatedVersions[i]); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unrelated guard %s", v.Key)
		}
		if id == "" {
			return relatedConflict()
		}
		if c.seen == nil {
			c.seen = make(map[guardTarget]bool)
		}
		key := guardTarget{g.Key, id}
		if !c.seen[key] {
			c.seen[key] = true
			c.checks = append(c.checks, guardCheck{g, id})
		}
	}
	return nil
}

// Check persisted snapshots before any writes. A staged parent must instead
// be the exact earlier plan in the same Action, never an arbitrary exemption.
func (c *relationChecks) checkVersion(ctx context.Context, tx TransactionExecutor, p recordmodel.RelatedTargetVersion) error {
	key := relationTarget{p.Object, p.ID}
	if p.UpdatedAt == "" {
		return relatedConflict()
	}
	if p.Staged {
		if c.staged[key] != p.UpdatedAt {
			return relatedConflict()
		}
		return nil
	}
	if version, ok := c.persisted[key]; ok {
		if version != p.UpdatedAt {
			return relatedConflict()
		}
		return nil
	}
	id := recordBusinessIDColumn(p.Object)
	statement, args, err := query.NewTenantSelectBuilder(c.repo.store.SQLRenderer, p.Object, p.TenantID).
		Columns(id).Where(query.And(query.Equal(id, p.ID), query.Equal("deleted", false),
		query.Equal("updated_at", recordTimestampDBValue(c.repo.store.RuntimeEngine, p.UpdatedAt)))).Limit(1).Build()
	if err != nil {
		return err
	}
	var found string
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return relatedConflict()
	}
	if err != nil {
		return err
	}
	if c.persisted == nil {
		c.persisted = make(map[relationTarget]string)
	}
	c.persisted[key] = p.UpdatedAt
	return nil
}

func (c *relationChecks) validate(ctx context.Context, tx TransactionExecutor, tenantID string) error {
	for _, check := range c.checks {
		if err := c.repo.checkRelationGuard(ctx, tx, tenantID, check); err != nil {
			return err
		}
	}
	return nil
}

// Integrity uses all live children in this tenant, independent of the actor's
// list scope. Read no child identifiers or counts. For a single-row ceiling the
// greatest normalized value is sufficient, even across different scales.
func (r RecordStore) checkRelationGuard(ctx context.Context, tx TransactionExecutor, tenantID string, check guardCheck) error {
	g := check.guard
	statement, args, err := query.NewTenantSelectBuilder(r.store.SQLRenderer, g.Parent, tenantID).
		Columns(g.Target.Key).Where(query.And(query.Equal(recordBusinessIDColumn(g.Parent), check.id), query.Equal("deleted", false))).Limit(1).Build()
	if err != nil {
		return err
	}
	var target any
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&target)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	} // checkProjectRelations rejects orphaned children
	if err != nil {
		return err
	}
	state := g.Target.Type == "select"
	if state && recordmodel.RelatedValueAllowed(*g, nil, target) {
		return nil
	}

	filter := query.And(query.Equal(g.RelationField, check.id), query.Equal("deleted", false))
	if g.StatusField != "" {
		options := make([]any, len(g.IncludedStatuses))
		for i, s := range g.IncludedStatuses {
			options[i] = s
		}
		filter = query.And(filter, query.In(g.StatusField, options...))
	}
	builder := query.NewTenantSelectBuilder(r.store.SQLRenderer, g.Child, tenantID).Where(filter).Limit(1)
	if state {
		builder.Columns(g.RelationField)
	} else {
		builder.Columns(g.Value.Key).OrderBy(query.Descending(g.Value.Key))
	}
	statement, args, err = builder.Build()
	if err != nil {
		return err
	}
	var raw any
	err = tx.QueryRowContext(ctx, statement, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if state {
		return relatedConflict()
	}
	value, err := r.storedRelationNumber(g.Value, raw)
	if err != nil {
		return err
	}
	limit, err := r.storedRelationNumber(g.Target, target)
	if err != nil {
		return err
	}
	if !recordmodel.RelatedValueAllowed(*g, value, limit) {
		return relatedConflict()
	}
	return nil
}
