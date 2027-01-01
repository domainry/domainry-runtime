package stock

import (
	"context"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
)

type OpenInput struct {
	SKU       string `json:"sku"`
	Quantity  int64  `json:"quantity"`
	UnitCents int64  `json:"unit_cents"`
}
type ReserveInput struct {
	Request    string `json:"request_no"`
	Quantity   int64  `json:"quantity"`
	TTLSeconds int64  `json:"ttl_seconds"`
}
type SettleInput struct {
	Request string `json:"request_no"`
}
type AuditInput struct{}
type StockReceipt struct {
	ID string `json:"id"`
}
type HoldReceipt struct {
	ID            string       `json:"id"`
	State         domain.State `json:"state"`
	Quantity      int64        `json:"quantity"`
	ExpiresAt     string       `json:"expires_at"`
	OriginalEntry string       `json:"hold_entry"`
}

type Opening interface {
	Create(context.Context, string, domain.Stock) (string, error)
}
type ReservationReader interface {
	LockStock(context.Context) (domain.Stock, error)
	Lookup(context.Context, string) (*domain.Hold, error)
}
type Adjustment interface {
	ReservationReader
	ActorID() string
	Now() time.Time
	Apply(context.Context, domain.Change) (domain.Hold, error)
}
type Audit interface {
	LockStock(context.Context) (domain.Stock, error)
	History(context.Context, domain.Stock) ([]domain.Hold, []domain.Movement, error)
	Balances(context.Context) (domain.Balances, error)
}

func Open(ctx context.Context, c Opening, in OpenInput) (StockReceipt, error) {
	s, err := domain.Open(in.SKU, in.Quantity, in.UnitCents)
	if err != nil {
		return StockReceipt{}, err
	}
	id, err := c.Create(ctx, in.SKU, s)
	return StockReceipt{ID: id}, err
}

func load(ctx context.Context, c ReservationReader, request string) (domain.Stock, *domain.Hold, error) {
	if err := domain.ValidateRequest(request); err != nil {
		return domain.Stock{}, nil, err
	}
	s, err := c.LockStock(ctx)
	if err != nil {
		return domain.Stock{}, nil, err
	}
	h, err := c.Lookup(ctx, request)
	return s, h, err
}

func Reserve(ctx context.Context, c Adjustment, in ReserveInput) (HoldReceipt, error) {
	s, h, err := load(ctx, c, in.Request)
	if err != nil {
		return HoldReceipt{}, err
	}
	next, err := s.Reserve(h, in.Request, c.ActorID(), in.Quantity, in.TTLSeconds, c.Now())
	if err != nil {
		return HoldReceipt{}, err
	}
	return apply(ctx, c, next)
}

func Settle(target domain.State) func(context.Context, Adjustment, SettleInput) (HoldReceipt, error) {
	return func(ctx context.Context, c Adjustment, in SettleInput) (HoldReceipt, error) {
		s, h, err := load(ctx, c, in.Request)
		if err != nil {
			return HoldReceipt{}, err
		}
		if h == nil {
			return HoldReceipt{}, domain.ErrUnavailable
		}
		next, err := s.Settle(*h, c.ActorID(), target, c.Now())
		if err != nil {
			return HoldReceipt{}, err
		}
		return apply(ctx, c, next)
	}
}

func apply(ctx context.Context, c Adjustment, next domain.Change) (HoldReceipt, error) {
	h := next.Hold
	if !next.Replay {
		saved, err := c.Apply(ctx, next)
		if err != nil {
			return HoldReceipt{}, err
		}
		h = saved
	}
	return HoldReceipt{ID: h.ID, State: h.State, Quantity: h.Quantity, ExpiresAt: h.ExpiresAt.Format(time.RFC3339Nano), OriginalEntry: h.Entry}, nil
}

func Reconcile(ctx context.Context, c Audit, _ AuditInput) (domain.Report, error) {
	s, err := c.LockStock(ctx)
	if err != nil {
		return domain.Report{}, err
	}
	holds, moves, err := c.History(ctx, s)
	if err != nil {
		return domain.Report{}, err
	}
	balances, err := c.Balances(ctx)
	if err != nil {
		return domain.Report{}, err
	}
	return s.Reconcile(holds, moves, balances)
}
