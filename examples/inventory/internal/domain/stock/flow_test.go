package stock

import (
	"testing"
	"time"
)

func TestReceiptAndReturnBounds(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	line := Supply{Purchase: "P", Line: "L", SKU: "USB", Quantity: 2, UnitCents: 125}
	card, err := line.Card()
	if err != nil || !card.Valid() || card.Available != 0 || card.Initial != 0 {
		t.Fatal(card, err)
	}
	s := card
	s.Available, s.Received = MaxInteger/125-1, MaxInteger/125-1
	if _, err := s.Receive(line, nil, "keeper", now); err != ErrInvalid {
		t.Fatalf("accepted unsafe receipt: %v", err)
	}
	line.Quantity = 1
	receipt, err := s.Receive(line, nil, "keeper", now)
	if err != nil || receipt.Amount != "1.25" {
		t.Fatal(receipt, err)
	}
	s.Available++
	s.Received++
	receipt.Move.Entry = "receipt"
	if next, err := s.Receive(line, &receipt.Move, "keeper", now); err != nil || !next.Replay {
		t.Fatalf("replay at capacity: %v %v", next, err)
	}
	if _, err := s.Receive(line, &receipt.Move, "other", now); err != ErrConflict {
		t.Fatalf("different operator: %v", err)
	}
	receipt.Move.Source = "other"
	if _, err := s.Receive(line, &receipt.Move, "keeper", now); err != ErrInconsistent {
		t.Fatalf("different source: %v", err)
	}
}

func TestReconcileReceiptsAndReturns(t *testing.T) {
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	s := Stock{SKU: "USB", Received: 3, Available: 2, Consumed: 1, UnitCents: 125}
	h := Hold{ID: "h", Request: "S", Owner: "user", Entry: "hold", Quantity: 3, Returned: 2, State: Consumed, ExpiresAt: now.Add(time.Minute), TTLSeconds: 60}
	in := Movement{Request: "L", Source: "P", Actor: "keeper", Entry: "receipt", State: Received, Quantity: 3, At: now}
	start := Movement{Request: h.Request, Actor: h.Owner, Entry: h.Entry, State: Held, Quantity: 3, At: now}
	out := Movement{Request: h.Request, Actor: h.Owner, Entry: "reversal", CostEntry: "sale", State: Consumed, Quantity: 3, At: now.Add(time.Second)}
	back := Movement{Request: "R", Source: h.Request, Actor: "keeper", Entry: "credit", CostEntry: "sale", State: Returned, Quantity: 2, At: now.Add(time.Minute)}
	balances := Balances{Held: "0.00", Consumed: "1.25", Received: "3.75"}
	check := func(moves []Movement, b Balances) error {
		_, err := s.Reconcile([]Hold{h}, moves, b)
		return err
	}
	if err := check([]Movement{back, out, start, in}, balances); err != nil {
		t.Fatalf("return before sale in cursor order: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func([]Movement)
	}{
		{"other sale", func(m []Movement) { m[0].Source = "unknown" }},
		{"other cost", func(m []Movement) { m[0].CostEntry = h.Entry }},
		{"over return", func(m []Movement) { m[0].Quantity++ }},
		{"under return", func(m []Movement) { m[0].Quantity-- }},
		{"early return", func(m []Movement) { m[0].At = now }},
		{"duplicate ledger entry", func(m []Movement) { m[3].Entry = back.Entry }},
		{"missing purchase", func(m []Movement) { m[3].Source = "" }},
		{"wrong quantity", func(m []Movement) { m[3].Quantity-- }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := []Movement{back, out, start, in}
			tc.edit(m)
			if err := check(m, balances); err != ErrInconsistent {
				t.Fatalf("missed drift: %v", err)
			}
		})
	}
	if check([]Movement{out, start, in}, balances) != ErrInconsistent || check([]Movement{back, out, start}, balances) != ErrInconsistent {
		t.Fatal("missing receipt or return")
	}
	duplicate := back
	duplicate.Entry, duplicate.Quantity, back.Quantity = "credit-2", 1, 1
	if check([]Movement{back, duplicate, out, start, in}, balances) != ErrInconsistent {
		t.Fatal("two individually balanced returns share one number")
	}
	back.Quantity = 2
	balances.Received = "3.74"
	if check([]Movement{back, out, start, in}, balances) != ErrInconsistent {
		t.Fatal("receipt value drift")
	}
}
