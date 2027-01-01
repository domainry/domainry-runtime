package stock

import (
	"testing"
	"time"
)

func TestReserveBounds(t *testing.T) {
	if _, err := Open("CPU", MaxInteger/125+1, 125); err != ErrInvalid {
		t.Fatal("opening valuation cannot exceed the safe integer range")
	}
	s, err := Open("CPU", MaxInteger, 1)
	if err != nil || s.Amount(MaxInteger) != "90071992547409.91" {
		t.Fatalf("largest safe opening: %v %v", s, err)
	}
	for _, tc := range []struct {
		ref      string
		qty, ttl int64
	}{
		{"", 1, 1}, {"a/b", 1, 1}, {"key", 0, 1}, {"key", 1, 0}, {"key", 1, 86401},
	} {
		if _, err := s.Reserve(nil, tc.ref, "buyer", tc.qty, tc.ttl, time.Now()); err != ErrInvalid {
			t.Errorf("invalid hold %+v: %v", tc, err)
		}
	}
}

func TestReconcileRejectsDrift(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	h := Hold{ID: "id", Request: "A", Owner: "user", Entry: "hold", Quantity: 2, State: Consumed, ExpiresAt: now.Add(time.Minute), TTLSeconds: 60}
	start := Movement{Request: h.Request, Actor: h.Owner, Entry: h.Entry, State: Held, Quantity: 2, At: now}
	finish := Movement{Request: h.Request, Actor: h.Owner, Entry: "reversal", CostEntry: "sale", State: Consumed, Quantity: 2, At: now.Add(time.Second)}
	s := Stock{Initial: 3, Available: 1, Consumed: 2, UnitCents: 125}
	type history struct {
		stock    Stock
		holds    []Hold
		moves    []Movement
		balances Balances
	}
	for _, tc := range []struct {
		name   string
		change func(*history)
	}{
		{"missing hold", func(v *history) { v.holds = nil }},
		{"duplicate hold", func(v *history) { v.holds = append(v.holds, h) }},
		{"missing settlement", func(v *history) { v.moves = v.moves[1:] }},
		{"missing reservation", func(v *history) { v.moves = v.moves[:1] }},
		{"extra settlement", func(v *history) { v.moves = append(v.moves, finish) }},
		{"wrong amount", func(v *history) { v.moves[0].Quantity++ }},
		{"unknown order", func(v *history) { v.moves[1].Request = "B" }},
		{"wrong actor", func(v *history) { v.moves[0].Actor = "other" }},
		{"bad original", func(v *history) { v.moves[1].Entry = "other" }},
		{"reused entry", func(v *history) { v.moves[0].CostEntry = start.Entry }},
		{"missing cost", func(v *history) { v.moves[0].CostEntry = "" }},
		{"invalid sequence", func(v *history) { v.moves[0].At = now.Add(-time.Second) }},
		{"late confirmation", func(v *history) { v.moves[0].At = h.ExpiresAt }},
		{"wrong state", func(v *history) { v.holds[0].State = Released }},
		{"still balanced but wrong", func(v *history) { v.stock.Available++; v.stock.Consumed-- }},
		{"cost changed", func(v *history) { v.stock.UnitCents++ }},
		{"missing ledger", func(v *history) { v.balances = Balances{} }},
		{"residual hold", func(v *history) { v.balances.Held = "0.01" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := history{s, []Hold{h}, []Movement{finish, start}, Balances{Held: "0.00", Consumed: "2.50"}}
			if _, err := v.stock.Reconcile(v.holds, v.moves, v.balances); err != nil {
				t.Fatalf("valid out-of-order movements: %v", err)
			}
			tc.change(&v)
			if _, err := v.stock.Reconcile(v.holds, v.moves, v.balances); err != ErrInconsistent {
				t.Fatalf("drift not detected: %v", err)
			}
		})
	}
}
