package purchase

import (
	"context"
	"errors"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

func (b *binding) ActorID() string { return b.actor }

func readRule(fields map[string]any) (domain.Rule, error) {
	version, err := integer(fields["rule_version"])
	if err != nil {
		return domain.Rule{}, err
	}
	limit, err := integer(fields["limit_cents"])
	if err != nil {
		return domain.Rule{}, err
	}
	return domain.Rule{Version: version, LimitCents: limit}, nil
}

// Publication is immediate. The latest committed version in this tenant
// supplies the rule at submission. A unique version prevents lost updates.
func (b *binding) CurrentRule(ctx context.Context) (domain.Rule, error) {
	rows, err := b.records.QueryRecords(ctx, runtimeext.RecordQuery{
		Operation: runtimeext.QueryList, ObjectKey: domain.RuleObject,
		Sorts: []runtimeext.Sort{{Field: "rule_version", Direction: "desc"}}, Limit: 1,
	})
	if err != nil {
		return domain.Rule{}, err
	}
	if len(rows.Records) == 0 && rows.NextCursor == "" {
		return domain.Rule{}, nil
	}
	if len(rows.Records) != 1 || rows.Records[0].ObjectKey != domain.RuleObject || rows.Records[0].ID == "" {
		return domain.Rule{}, domain.ErrIncomplete
	}
	return readRule(rows.Records[0].Fields)
}

func (b *binding) AppendRule(ctx context.Context, r domain.Rule) error {
	_, err := recordop.Create(ctx, b.records, domain.RuleObject, map[string]any{
		"rule_version": r.Version, "limit_cents": r.LimitCents,
		"effective_at": time.Now().UTC().Format(time.RFC3339Nano), "published_by": b.actor,
	})
	// A competing writer may commit between CurrentRule and creation
	// validation. Only the rule version collision is a business conflict.
	var conflict interface {
		ErrorCode() string
		ErrorParams() map[string]string
	}
	if errors.As(err, &conflict) && conflict.ErrorCode() == "backend.unique.field" && conflict.ErrorParams()["field"] == "rule_version" {
		return domain.ErrRuleVersion
	}
	return err
}

func (b *binding) SaveDecision(ctx context.Context, d domain.Decision) error {
	if d.OrderID != b.orderID || d.Actor != b.actor || b.revision == 0 || b.revision+1 != d.Revision {
		return domain.ErrIncomplete
	}
	fields := map[string]any{"status": d.To, "revision": d.Revision}
	if d.From == domain.Draft {
		fields["rule_version"], fields["limit_cents"] = d.Rule.Version, d.Rule.LimitCents
	}
	if err := b.updateHeader(ctx, d.From, fields); err != nil {
		return err
	}
	_, err := recordop.Create(ctx, b.records, domain.DecisionObject, map[string]any{
		"purchase": b.orderID, "revision": d.Revision, "applicant": d.Applicant, "actor": b.actor,
		"before_status": d.From, "after_status": d.To, "total_cents": d.TotalCents,
		"rule_version": d.Rule.Version, "limit_cents": d.Rule.LimitCents, "decided_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
	return err
}

// Policies are checked by Runtime even outside of these project handlers.
func Policies() []runtimeext.RecordPolicySet {
	terms := []string{"applicant", "supplier", "line_count", "total_cents", "quote", "contract_version", "delivery_at"}
	frozen := append(terms, "rule_version", "limit_cents")
	return []runtimeext.RecordPolicySet{{
		ObjectKey: domain.OrderObject,
		StateMachine: &runtimeext.StateMachine{Key: "purchase_flow", Field: "status", Initial: domain.Draft, Transitions: []runtimeext.Transition{
			{From: domain.Draft, To: "deleted", ActionKey: domain.DiscardAction},
			{From: domain.Draft, To: domain.PendingReview, ActionKey: domain.SubmitAction, RequiredFields: []string{"rule_version", "limit_cents"}, UnchangedFields: terms},
			{From: domain.Draft, To: domain.PendingManager, ActionKey: domain.SubmitAction, RequiredFields: []string{"rule_version", "limit_cents"}, UnchangedFields: terms},
			{From: domain.PendingReview, To: domain.Approved, ActionKey: domain.ReviewAction, UnchangedFields: frozen},
			{From: domain.PendingManager, To: domain.Approved, ActionKey: domain.ApproveAction, UnchangedFields: frozen},
		}},
		FieldLocks: []runtimeext.FieldLock{
			{Key: "draft_identity", StateField: "status", States: []string{domain.Draft}, Fields: []string{"supplier", "applicant", "quote", "contract_version", "delivery_at"}},
			{Key: "submitted_terms", StateField: "status", States: []string{domain.PendingReview, domain.PendingManager, domain.Approved}, Fields: frozen},
		},
	}}
}
