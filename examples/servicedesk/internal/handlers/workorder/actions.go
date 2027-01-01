package workorder

import (
	"context"

	domain "github.com/domainry/domainry-runtime/examples/servicedesk/internal/domain/workorder"
)

type OpenInput struct {
	Customer  string `json:"customer"`
	Equipment string `json:"equipment"`
}
type MoveInput struct {
	Revision int64 `json:"revision"`
}
type Receipt struct {
	ID       string        `json:"id"`
	Status   domain.Status `json:"status"`
	Revision int64         `json:"revision"`
}

type Opening interface {
	Create(context.Context, domain.Order) (string, error)
}

type Assignment interface {
	ActorID() string
	Load(context.Context) (domain.Order, error)
	Save(context.Context, domain.Order, domain.Order) (string, error)
}

func Open(ctx context.Context, c Opening, in OpenInput) (Receipt, error) {
	o, err := domain.Open(in.Customer, in.Equipment)
	if err != nil {
		return Receipt{}, err
	}
	id, err := c.Create(ctx, o)
	if err != nil {
		return Receipt{}, err
	}
	return Receipt{ID: id, Status: o.Status, Revision: o.Revision}, nil
}

func Move(target domain.Status) func(context.Context, Assignment, MoveInput) (Receipt, error) {
	return func(ctx context.Context, c Assignment, in MoveInput) (Receipt, error) {
		before, err := c.Load(ctx)
		if err != nil {
			return Receipt{}, err
		}
		next, err := before.Move(target, in.Revision, c.ActorID())
		if err != nil {
			return Receipt{}, err
		}
		id, err := c.Save(ctx, before, next)
		if err != nil {
			return Receipt{}, err
		}
		return Receipt{ID: id, Status: next.Status, Revision: next.Revision}, nil
	}
}
