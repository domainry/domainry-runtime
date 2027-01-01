// Package stock models one SKU at a fixed unit cost.
package stock

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type State string

const (
	Held     State = "held"
	Consumed State = "consumed"
	Released State = "released"
	Expired  State = "expired"
	Received State = "received"
	Returned State = "returned"
	// Quantities and cent amounts also cross JSON number boundaries.
	MaxInteger int64 = 1<<53 - 1
)

var (
	ErrInvalid      = errors.New("invalid stock or reservation")
	ErrInsufficient = errors.New("insufficient stock")
	ErrConflict     = errors.New("reservation source already used")
	ErrUnavailable  = errors.New("reservation is not available to this actor")
	ErrFinal        = errors.New("reservation already settled")
	ErrExpired      = errors.New("reservation has expired")
	ErrEarly        = errors.New("reservation has not expired")
	ErrInconsistent = errors.New("stock, movement history or ledger is inconsistent")
	validRequest    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,63}$`)
)

type Stock struct {
	SKU                       string
	Initial, Received         int64
	Available, Held, Consumed int64
	UnitCents                 int64
}

func Open(sku string, quantity, unitCents int64) (Stock, error) {
	s := Stock{SKU: sku, Initial: quantity, Available: quantity, UnitCents: unitCents}
	if strings.TrimSpace(sku) != sku || sku == "" || utf8.RuneCountInString(sku) > 64 || quantity <= 0 || !s.Valid() {
		return Stock{}, ErrInvalid
	}
	return s, nil
}

func (s Stock) Valid() bool {
	if s.UnitCents <= 0 || s.UnitCents > MaxInteger || s.Initial < 0 || s.Received < 0 || s.Initial > MaxInteger/s.UnitCents-s.Received {
		return false
	}
	total := s.Initial + s.Received
	return s.Available >= 0 && s.Available <= total && s.Held >= 0 && s.Held <= total && s.Consumed >= 0 && s.Consumed <= total &&
		s.Available+s.Held+s.Consumed == total
}

func (s Stock) Amount(quantity int64) string {
	cents := quantity * s.UnitCents
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

type Hold struct {
	ID, Request, Owner, Entry string
	State                     State
	Quantity, TTLSeconds      int64
	Returned                  int64
	ExpiresAt                 time.Time
}

func (h Hold) Valid() bool {
	return h.ID != "" && validRequest.MatchString(h.Request) && h.Owner != "" && h.Entry != "" &&
		!h.ExpiresAt.IsZero() && h.Quantity > 0 && h.Quantity <= MaxInteger &&
		h.TTLSeconds > 0 && h.TTLSeconds <= 86400 &&
		h.Returned >= 0 && h.Returned <= h.Quantity && (h.Returned == 0 || h.State == Consumed) &&
		(h.State == Held || h.State == Released || h.State == Expired || h.State == Consumed)
}

func (h Hold) reservedAt() time.Time {
	return h.ExpiresAt.Add(-time.Duration(h.TTLSeconds) * time.Second)
}

type Change struct {
	Hold   Hold
	At     time.Time
	Amount string
	Replay bool
}

func ValidateRequest(request string) error {
	if !validRequest.MatchString(request) {
		return ErrInvalid
	}
	return nil
}

// Each source belongs to a single SKU. A retry with another Action key
// may return the existing reservation but can never acquire it again.
func (s Stock) Reserve(existing *Hold, request, actor string, qty, ttl int64, now time.Time) (Change, error) {
	if !s.Valid() {
		return Change{}, ErrInconsistent
	}
	if ValidateRequest(request) != nil || actor == "" || qty <= 0 || ttl < 1 || ttl > 86400 || now.IsZero() {
		return Change{}, ErrInvalid
	}
	if existing != nil {
		if !existing.Valid() || existing.Request != request || existing.Quantity > s.Initial+s.Received {
			return Change{}, ErrInconsistent
		}
		if existing.Owner != actor || existing.Quantity != qty || existing.TTLSeconds != ttl {
			return Change{}, ErrConflict
		}
		return Change{Hold: *existing, Replay: true}, nil
	}
	if qty > s.Available {
		return Change{}, ErrInsufficient
	}
	h := Hold{Request: request, Owner: actor, Quantity: qty, TTLSeconds: ttl, State: Held, ExpiresAt: now.Add(time.Duration(ttl) * time.Second)}
	return Change{Hold: h, Amount: s.Amount(qty), At: now}, nil
}

func (s Stock) Settle(h Hold, actor string, target State, now time.Time) (Change, error) {
	if !s.Valid() || !h.Valid() || h.Quantity > s.Initial+s.Received {
		return Change{}, ErrInconsistent
	}
	if now.IsZero() || actor == "" || target != Expired && target != Consumed && target != Released {
		return Change{}, ErrInvalid
	}
	if target != Expired && h.Owner != actor {
		return Change{}, ErrUnavailable
	}
	if h.State == target {
		return Change{Hold: h, Replay: true}, nil
	}
	if h.State != Held {
		return Change{}, ErrFinal
	}
	if now.Before(h.reservedAt()) {
		return Change{}, ErrInconsistent
	}
	if target == Expired && now.Before(h.ExpiresAt) {
		return Change{}, ErrEarly
	}
	if target != Expired && !now.Before(h.ExpiresAt) {
		return Change{}, ErrExpired
	}
	if s.Held < h.Quantity {
		return Change{}, ErrInconsistent
	}
	h.State = target
	return Change{Hold: h, Amount: s.Amount(h.Quantity), At: now}, nil
}
