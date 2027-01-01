package purchase

import (
	"context"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
)

type PublishInput struct {
	ExpectedVersion int64 `json:"expected_version"`
	LimitCents      int64 `json:"limit_cents"`
}
type RevisionInput struct {
	Revision int64 `json:"revision"`
}
type DecisionReceipt struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Revision    int64  `json:"revision"`
	RuleVersion int64  `json:"rule_version"`
}

type PublishCapabilities interface {
	CurrentRule(context.Context) (domain.Rule, error)
	AppendRule(context.Context, domain.Rule) error
}

func Publish(ctx context.Context, c PublishCapabilities, in PublishInput) (domain.Rule, error) {
	current, err := c.CurrentRule(ctx)
	if err != nil {
		return domain.Rule{}, err
	}
	next, err := current.Next(in.ExpectedVersion, in.LimitCents)
	if err != nil {
		return domain.Rule{}, err
	}
	if err = c.AppendRule(ctx, next); err != nil {
		return domain.Rule{}, err
	}
	return next, nil
}

type DecisionCapabilities interface {
	ActorID() string
	LoadForUpdate(context.Context) (domain.Order, error)
	SaveDecision(context.Context, domain.Decision) error
}

type SubmitCapabilities interface {
	ActorID() string
	LoadForUpdate(context.Context) (domain.Order, error)
	SaveDecision(context.Context, domain.Decision) error
	CurrentRule(context.Context) (domain.Rule, error)
}

func Submit(ctx context.Context, c SubmitCapabilities, in RevisionInput) (DecisionReceipt, error) {
	order, err := c.LoadForUpdate(ctx)
	if err != nil {
		return DecisionReceipt{}, err
	}
	rule, err := c.CurrentRule(ctx)
	if err != nil {
		return DecisionReceipt{}, err
	}
	d, err := order.Submit(in.Revision, c.ActorID(), rule)
	if err != nil {
		return DecisionReceipt{}, err
	}
	return persist(ctx, c, d)
}

func Review(ctx context.Context, c DecisionCapabilities, in RevisionInput) (DecisionReceipt, error) {
	return approve(ctx, c, in, domain.PendingReview)
}

func Approve(ctx context.Context, c DecisionCapabilities, in RevisionInput) (DecisionReceipt, error) {
	return approve(ctx, c, in, domain.PendingManager)
}

func approve(ctx context.Context, c DecisionCapabilities, in RevisionInput, lane string) (DecisionReceipt, error) {
	order, err := c.LoadForUpdate(ctx)
	if err != nil {
		return DecisionReceipt{}, err
	}
	d, err := order.Approve(in.Revision, c.ActorID(), lane)
	if err != nil {
		return DecisionReceipt{}, err
	}
	return persist(ctx, c, d)
}

func persist(ctx context.Context, c DecisionCapabilities, d domain.Decision) (DecisionReceipt, error) {
	if err := c.SaveDecision(ctx, d); err != nil {
		return DecisionReceipt{}, err
	}
	return DecisionReceipt{ID: d.OrderID, Revision: d.Revision, Status: d.To, RuleVersion: d.Rule.Version}, nil
}
