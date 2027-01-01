package stock

import (
	"context"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
)

type SupplyInput struct {
	Purchase string `json:"purchase_id"`
	Line     string `json:"line_id"`
}

type ReturnInput struct {
	Request  string `json:"request_no"`
	Number   string `json:"return_no"`
	Quantity int64  `json:"quantity"`
}

type TransferReceipt struct {
	Entry    string `json:"entry"`
	Quantity int64  `json:"quantity"`
}

type SupplyReader interface {
	Supply(context.Context, string, string) (domain.Supply, error)
}

type Registration interface {
	Opening
	SupplyReader
}

type MovementReader interface {
	ActorID() string
	Now() time.Time
	LookupMovement(context.Context, domain.State, string) (*domain.Movement, error)
}

type Receiving interface {
	MovementReader
	SupplyReader
	LockStock(context.Context) (domain.Stock, error)
	SaveReceipt(context.Context, domain.Stock, domain.Transfer) (string, error)
}

type Returning interface {
	MovementReader
	ReservationReader
	SaveReturn(context.Context, domain.Hold, domain.Transfer) (string, error)
}

func Register(ctx context.Context, c Registration, in SupplyInput) (StockReceipt, error) {
	line, err := c.Supply(ctx, in.Purchase, in.Line)
	if err != nil {
		return StockReceipt{}, err
	}
	card, err := line.Card()
	if err != nil {
		return StockReceipt{}, err
	}
	id, err := c.Create(ctx, card.SKU, card)
	return StockReceipt{ID: id}, err
}

func Receive(ctx context.Context, c Receiving, in SupplyInput) (TransferReceipt, error) {
	s, err := c.LockStock(ctx)
	if err != nil {
		return TransferReceipt{}, err
	}
	line, err := c.Supply(ctx, in.Purchase, in.Line)
	if err != nil {
		return TransferReceipt{}, err
	}
	prior, err := c.LookupMovement(ctx, domain.Received, line.Line)
	if err != nil {
		return TransferReceipt{}, err
	}
	next, err := s.Receive(line, prior, c.ActorID(), c.Now())
	if err != nil {
		return TransferReceipt{}, err
	}
	entry := next.Move.Entry
	if !next.Replay {
		entry, err = c.SaveReceipt(ctx, s, next)
	}
	return TransferReceipt{Entry: entry, Quantity: next.Move.Quantity}, err
}

func Return(ctx context.Context, c Returning, in ReturnInput) (TransferReceipt, error) {
	if domain.ValidateRequest(in.Number) != nil || in.Quantity <= 0 {
		return TransferReceipt{}, domain.ErrInvalid
	}
	s, h, err := load(ctx, c, in.Request)
	if err != nil {
		return TransferReceipt{}, err
	}
	if h == nil {
		return TransferReceipt{}, domain.ErrUnavailable
	}
	if h.State != domain.Consumed {
		return TransferReceipt{}, domain.ErrUnshipped
	}
	sale, err := c.LookupMovement(ctx, domain.Consumed, in.Request)
	if err != nil {
		return TransferReceipt{}, err
	}
	if sale == nil {
		return TransferReceipt{}, domain.ErrInconsistent
	}
	prior, err := c.LookupMovement(ctx, domain.Returned, in.Number)
	if err != nil {
		return TransferReceipt{}, err
	}
	next, err := s.Return(*h, *sale, prior, in.Number, in.Quantity, c.ActorID(), c.Now())
	if err != nil {
		return TransferReceipt{}, err
	}
	entry := next.Move.Entry
	if !next.Replay {
		entry, err = c.SaveReturn(ctx, *h, next)
	}
	return TransferReceipt{Entry: entry, Quantity: next.Move.Quantity}, err
}
