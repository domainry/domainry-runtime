package inventory

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
)

func TestInventorySameSourceConcurrentRetries(t *testing.T) {
	f := newFixture(t)
	id := f.open("USB", 1)
	type result struct {
		data map[string]any
		err  error
	}
	const count = 10
	start := make(chan struct{})
	replies := make(chan result, count)
	for i := range count {
		go func() {
			<-start
			r, err := f.invoke(f.clerk, "reserve", id, fmt.Sprintf("attempt-%d", i), reserve("one-order", 1))
			data, _ := r.Output["data"].(map[string]any)
			replies <- result{data, err}
		}()
	}
	close(start)
	var holdID, entry string
	for range count {
		got := <-replies
		h, _ := got.data["id"].(string)
		e, _ := got.data["hold_entry"].(string)
		if got.err != nil || h == "" || e == "" || holdID != "" && (holdID != h || entry != e) {
			t.Errorf("retry returned %v, %v", got.data, got.err)
		}
		holdID, entry = h, e
	}
	f.audit(id, "audit", domain.Report{Held: 1, Holds: 1, Movements: 1, HeldValue: "1.25", ConsumedValue: "0.00"})
}

func TestInventoryConcurrentSettlement(t *testing.T) {
	for _, tc := range []struct {
		name, other, winner string
		offset              time.Duration
	}{
		{"before_deadline", "expire", "confirm", time.Minute - time.Millisecond},
		{"at_deadline", "expire", "expire", time.Minute},
		{"owner_changes_mind", "release", "", time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := initialTime()
			f := inventoryFixture(t, filepath.Join(t.TempDir(), "stock.db"), func() time.Time { return now }, nil)
			id := f.open("CPU", 1)
			f.apply(f.clerk, "reserve", id, "first", reserve("A", 1))
			now = now.Add(tc.offset)
			start := make(chan struct{})
			type result struct {
				op  string
				err error
			}
			results := make(chan result, 2)
			for _, op := range []string{"confirm", tc.other} {
				go func() {
					actor := f.clerk
					if op == "expire" {
						actor = f.expiry
					}
					<-start
					_, err := f.invoke(actor, op, id, op, source("A"))
					results <- result{op, err}
				}()
			}
			close(start)
			winner, loser := <-results, <-results
			if winner.err != nil {
				winner, loser = loser, winner
			}
			if winner.err != nil || loser.err == nil || tc.winner != "" && winner.op != tc.winner {
				t.Fatalf("expected one settlement, got %s=%v and %s=%v", winner.op, winner.err, loser.op, loser.err)
			}
			code := apperror.CodeOf(loser.err)
			if code != "stock.already_settled" && !(loser.op == "expire" && code == "stock.not_due") && !(winner.op == "expire" && code == "stock.expired") {
				t.Fatalf("unexpected rejection %s: %v", code, loser.err)
			}
			report := domain.Report{Available: 1, Holds: 1, Movements: 2, HeldValue: "0.00", ConsumedValue: "0.00"}
			wantState := map[string]string{"release": "released", "expire": "expired", "confirm": "consumed"}[winner.op]
			if winner.op == "confirm" {
				report.Available, report.Consumed, report.ConsumedValue = 0, 1, "1.25"
			}
			if rows := f.rows("stock_hold"); len(rows) != 1 || rows[0].Data["state"] != wantState {
				t.Fatalf("expected %s, got %v", wantState, rows)
			}
			f.audit(id, "audit", report)
		})
	}
}
