package stock

import "time"

type Movement struct {
	Source                           string // Approved purchase for receipts, original sale for returns.
	Request, Actor, Entry, CostEntry string
	State                            State
	Quantity                         int64
	At                               time.Time
}

// The expiry worker may settle only from the deadline onward. Owner actions
// are valid from reservation time up to (but excluding) the deadline.
func (m Movement) matches(h Hold) bool {
	if m.Source != "" || h.ID == "" || m.Quantity != h.Quantity || m.Actor == "" || m.At.IsZero() {
		return false
	}
	if m.State == Held {
		return m.Actor == h.Owner && m.Entry == h.Entry && m.At.Equal(h.reservedAt())
	}
	if m.State != h.State {
		return false
	}
	if m.State == Expired {
		return !m.At.Before(h.ExpiresAt)
	}
	return m.Actor == h.Owner && !m.At.Before(h.reservedAt()) && m.At.Before(h.ExpiresAt)
}

type Balances struct {
	Held, Consumed, Received string
}

type Report struct {
	Received      int64  `json:"received"`
	Returned      int64  `json:"returned"`
	ReceivedValue string `json:"received_value,omitempty"`
	Available     int64  `json:"available"`
	Held          int64  `json:"held"`
	Consumed      int64  `json:"consumed"`
	Holds         int    `json:"reservations"`
	Movements     int    `json:"movements"`
	HeldValue     string `json:"held_value"`
	ConsumedValue string `json:"consumed_value"`
}

// Reconcile independently rebuilds the counters. Each reservation requires
// exactly one initial movement and at most one terminal movement, regardless
// of the order in which the Runtime returns pages.
func (s Stock) Reconcile(holds []Hold, moves []Movement, balances Balances) (Report, error) {
	if !s.Valid() {
		return Report{}, ErrInconsistent
	}
	pending := make(map[string]Hold, len(holds))
	finished := make(map[string]Hold)
	outstanding := make(map[string]int64)
	var held, consumed, returned int64
	for _, h := range holds {
		if !h.Valid() || h.Quantity > s.Initial+s.Received || pending[h.Request].ID != "" {
			return Report{}, ErrInconsistent
		}
		pending[h.Request] = h
		if h.State == Held {
			held += h.Quantity
		} else {
			finished[h.Request] = h
		}
		if h.State == Consumed {
			consumed += h.Quantity - h.Returned
			outstanding[h.Request] = h.Returned
			returned += h.Returned
		}
		if held+consumed > s.Initial+s.Received || returned > MaxInteger {
			return Report{}, ErrInconsistent
		}
	}
	entries := map[string]bool{}
	lines := map[string]bool{}
	sales := map[string]Movement{}
	returns := map[string]Movement{}
	var received int64
	for _, m := range moves {
		if m.Entry == "" || entries[m.Entry] || m.Actor == "" || m.At.IsZero() || m.Quantity <= 0 {
			return Report{}, ErrInconsistent
		}
		entries[m.Entry] = true
		switch m.State {
		case Received:
			if ValidateRequest(m.Request) != nil || ValidateRequest(m.Source) != nil || lines[m.Request] || m.CostEntry != "" || m.Quantity > s.Received-received {
				return Report{}, ErrInconsistent
			}
			lines[m.Request] = true
			received += m.Quantity
			continue
		case Returned:
			if ValidateRequest(m.Request) != nil || returns[m.Request].Entry != "" {
				return Report{}, ErrInconsistent
			}
			returns[m.Request] = m
			continue
		}
		h := pending[m.Request]
		if m.State != Held {
			h = finished[m.Request]
		}
		if !m.matches(h) {
			return Report{}, ErrInconsistent
		}
		if m.State == Consumed {
			sales[m.Request] = m
			if m.CostEntry == "" || entries[m.CostEntry] {
				return Report{}, ErrInconsistent
			}
			entries[m.CostEntry] = true
		} else if m.CostEntry != "" {
			return Report{}, ErrInconsistent
		}
		if m.State == Held {
			delete(pending, m.Request)
		} else {
			delete(finished, m.Request)
		}
	}
	// A return may precede its original sale in the cursor order.
	for _, m := range returns {
		sale, ok := sales[m.Source]
		if !ok || sale.CostEntry != m.CostEntry || m.At.Before(sale.At) || m.Quantity > outstanding[m.Source] {
			return Report{}, ErrInconsistent
		}
		outstanding[m.Source] -= m.Quantity
	}
	for _, qty := range outstanding {
		if qty != 0 {
			return Report{}, ErrInconsistent
		}
	}
	if len(pending) != 0 || len(finished) != 0 || s.Held != held || s.Consumed != consumed || s.Received != received {
		return Report{}, ErrInconsistent
	}
	report := Report{
		Received: received, Returned: returned,
		Available: s.Initial + received - held - consumed, Held: held, Consumed: consumed,
		Holds: len(holds), Movements: len(moves),
		HeldValue: s.Amount(held), ConsumedValue: s.Amount(consumed),
	}
	if received > 0 {
		report.ReceivedValue = s.Amount(received)
	}
	if report.HeldValue != balances.Held || report.ConsumedValue != balances.Consumed || report.ReceivedValue != balances.Received {
		return Report{}, ErrInconsistent
	}
	return report, nil
}
