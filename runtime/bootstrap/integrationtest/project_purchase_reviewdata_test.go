//go:build darwin || linux

package integrationtest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/domainry/domainry-runtime/examples/procurement"
	"github.com/domainry/domainry-runtime/examples/procurement/reviewdata"
)

// Use the real example actions, ledger of approval decisions, SQLite and
// idempotent receipts. Each host releases its connections before maintenance.
func TestPurchaseReviewDataReset(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data")
	db := filepath.Join(data, "runtime.db")
	acquire := func(t *testing.T) *reviewdata.Store {
		t.Helper()
		s, err := reviewdata.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	host := func(name string, exercise func(*testing.T, purchaseFixture)) {
		t.Helper()
		ok := t.Run(name, func(t *testing.T) {
			if err := acquire(t).Prepare(); err != nil {
				t.Fatal(err)
			}
			p := openPurchases(t, procurement.Model(), db, nil)
			exercise(t, p)
		})
		if !ok {
			t.FailNow()
		}
		// Mirror review.sh's 0077 umask without changing process-wide state.
		files, err := os.ReadDir(data)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			if err := os.Chmod(filepath.Join(data, file.Name()), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	counts := func(t *testing.T, p purchaseFixture, orders, decisions, rules int) {
		t.Helper()
		for key, want := range map[string]int{"purchase": orders, "purchase_line": orders * 2, "purchase_decision": decisions, "purchase_rule": rules} {
			if n := len(p.rows(key)); n != want {
				t.Fatalf("%s: got %d, want %d", key, n, want)
			}
		}
	}
	var approved, pending, fresh, first, second string
	host("original", func(t *testing.T, p purchaseFixture) {
		p.publish(0, 500000)
		approved = p.openAmount("approved", 500000)
		pending = p.openAmount("pending", 600000)
		p.apply("submit", approved, "submit-approved", purchaseRevision(1))
		p.apply("submit", pending, "submit-pending", purchaseRevision(1))
		p.perform(p.actor("reviewer", "reviewer"), "review", approved, "accept", purchaseRevision(2))
		counts(t, p, 2, 3, 1)
	})
	if !t.Run("archive", func(t *testing.T) {
		var err error
		first, err = acquire(t).Reset()
		if err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}
	host("fresh", func(t *testing.T, p purchaseFixture) {
		counts(t, p, 0, 0, 0)
		p.publish(0, 800000)
		fresh = p.openAmount("pending", 600000)
		if fresh == pending {
			t.Fatal("old idempotency receipt returned to new run")
		}
		p.apply("submit", fresh, "submit-pending", purchaseRevision(1))
		p.terms(fresh, "pending_review", 2, 1, 800000, 600000)
		counts(t, p, 1, 1, 1)
	})
	if !t.Run("protect_new_run", func(t *testing.T) {
		s := acquire(t)
		if err := s.Restore(first); err == nil {
			t.Fatal("restore overwrote active data")
		}
		var err error
		second, err = s.Reset()
		if err != nil || second == first {
			t.Fatalf("failed to archive second run: %v", err)
		}
		if err := s.Restore(first); err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}
	host("restored", func(t *testing.T, p purchaseFixture) {
		p.terms(approved, "approved", 3, 1, 500000, 500000)
		p.terms(pending, "pending_manager", 2, 1, 500000, 600000)
		if got := p.openAmount("pending", 600000); got != pending {
			t.Fatal("lost original receipt")
		}
		p.perform(p.actor("reviewer", "reviewer"), "review", approved, "accept", purchaseRevision(2))
		counts(t, p, 2, 3, 1)
		p.perform(p.actor("manager", "manager"), "approve", pending, "accept-pending", purchaseRevision(2))
		p.terms(pending, "approved", 3, 1, 500000, 600000)
		counts(t, p, 2, 4, 1)
	})
	if !t.Run("return_to_second", func(t *testing.T) {
		s := acquire(t)
		if _, err := s.Reset(); err != nil {
			t.Fatal(err)
		}
		if err := s.Restore(second); err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}
	host("independent", func(t *testing.T, p purchaseFixture) {
		p.terms(fresh, "pending_review", 2, 1, 800000, 600000)
		counts(t, p, 1, 1, 1)
	})
}
