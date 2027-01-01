package stock

import (
	"errors"
	"time"
)

var (
	ErrApproval  = errors.New("purchase has not been approved")
	ErrMismatch  = errors.New("stock does not match approved SKU and unit cost")
	ErrReturn    = errors.New("quantity exceeds the remaining shipment")
	ErrUnshipped = errors.New("only a confirmed shipment can be returned")
)

// Supply is a snapshot of one approved purchase line read in this transaction.
// Neither the SKU nor the valuation can be supplied by the receiving operator.
type Supply struct {
	Purchase, Line, SKU string
	Quantity, UnitCents int64
}

func (line Supply) Card() (Stock, error) {
	if !validRequest.MatchString(line.Purchase) || !validRequest.MatchString(line.Line) {
		return Stock{}, ErrInvalid
	}
	s, err := Open(line.SKU, line.Quantity, line.UnitCents)
	if err != nil {
		return Stock{}, err
	}
	// Creating a card does not receive goods or create a ledger posting.
	s.Initial, s.Available = 0, 0
	return s, nil
}

func (line Supply) Matches(s Stock, m Movement) bool {
	return m.State == Received && m.Request == line.Line && m.Source == line.Purchase &&
		line.SKU == s.SKU && line.UnitCents == s.UnitCents && m.Quantity == line.Quantity
}

// A transfer is a new append-only movement or the receipt of an existing one.
type Transfer struct {
	Move   Movement
	Amount string
	Replay bool
}

func (s Stock) Receive(line Supply, prior *Movement, actor string, at time.Time) (Transfer, error) {
	if !s.Valid() {
		return Transfer{}, ErrInconsistent
	}
	if _, err := line.Card(); err != nil || actor == "" || at.IsZero() {
		return Transfer{}, ErrInvalid
	}
	m := Movement{State: Received, Request: line.Line, Source: line.Purchase, Actor: actor, Quantity: line.Quantity, At: at}
	if !line.Matches(s, m) {
		return Transfer{}, ErrMismatch
	}
	if prior != nil {
		if !line.Matches(s, *prior) || prior.Entry == "" || prior.CostEntry != "" || prior.At.IsZero() || s.Received < line.Quantity {
			return Transfer{}, ErrInconsistent
		}
		if prior.Actor != actor {
			return Transfer{}, ErrConflict
		}
		return Transfer{Move: *prior, Replay: true}, nil
	}
	if line.Quantity > MaxInteger/s.UnitCents-s.Initial-s.Received {
		return Transfer{}, ErrInvalid
	}
	return Transfer{Move: m, Amount: s.Amount(m.Quantity)}, nil
}

// Return is a physical receipt after shipment. The original confirmation and
// cost entry remain intact, including when a second return completes the sale.
func (s Stock) Return(h Hold, sale Movement, prior *Movement, number string, qty int64, actor string, at time.Time) (Transfer, error) {
	if !validRequest.MatchString(number) || qty <= 0 || actor == "" || at.IsZero() {
		return Transfer{}, ErrInvalid
	}
	if !s.Valid() || !h.Valid() || h.Quantity > s.Initial+s.Received {
		return Transfer{}, ErrInconsistent
	}
	if h.State != Consumed {
		return Transfer{}, ErrUnshipped
	}
	if sale.Request != h.Request || sale.State != Consumed || !sale.matches(h) || sale.CostEntry == "" || sale.Entry == "" ||
		sale.CostEntry == sale.Entry || sale.CostEntry == h.Entry || sale.Entry == h.Entry {
		return Transfer{}, ErrInconsistent
	}
	if prior != nil {
		if prior.Actor != actor || prior.Source != h.Request || prior.Quantity != qty {
			return Transfer{}, ErrConflict
		}
		if prior.Request != number || prior.State != Returned || prior.Entry == "" || prior.CostEntry != sale.CostEntry ||
			prior.At.Before(sale.At) || h.Returned < qty {
			return Transfer{}, ErrInconsistent
		}
		return Transfer{Move: *prior, Replay: true}, nil
	}
	if qty > h.Quantity-h.Returned {
		return Transfer{}, ErrReturn
	}
	if qty > s.Consumed || at.Before(sale.At) {
		return Transfer{}, ErrInconsistent
	}
	m := Movement{State: Returned, Request: number, Source: h.Request, Actor: actor, Quantity: qty, At: at, CostEntry: sale.CostEntry}
	return Transfer{Move: m, Amount: s.Amount(qty)}, nil
}
