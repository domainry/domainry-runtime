package purchase

import (
	"strings"
	"testing"
)

func TestQuoteBelongsToSupplierAndCannotBeReplaced(t *testing.T) {
	p, err := Open(" S ", []Item{{"A", 1, 100}})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []Quote{{"", "S"}, {" x", "S"}, {"x", "X"}} {
		if _, err := p.WithQuote(q); err != ErrInvalidQuote {
			t.Fatalf("unexpected quote acceptance for %v: %v", q, err)
		}
	}
	bound, err := p.WithQuote(Quote{"q", "S"})
	if err != nil || bound.Header.QuoteID != "q" || p.Header.QuoteID != "" {
		t.Fatal("invalid binding or mutated original")
	}
	if _, err := bound.WithQuote(Quote{"y", "S"}); err != ErrInvalidQuote {
		t.Fatal("replaced a bound quote")
	}
	p.Header.ID = "existing"
	if _, err := p.WithQuote(Quote{"q", "S"}); err != ErrInvalidQuote {
		t.Fatal("attached quote outside creation")
	}
}

func TestOpenAmountsAndLimits(t *testing.T) {
	valid := Item{"A", 2, 150}
	for _, tc := range []struct {
		name, supplier string
		items          []Item
		want           error
	}{
		{"missing supplier", " ", []Item{valid}, ErrInvalidOrder},
		{"long supplier", strings.Repeat("名", 121), []Item{valid}, ErrInvalidOrder},
		{"empty", "S", nil, ErrInvalidOrder},
		{"too many", "S", make([]Item, 101), ErrInvalidOrder},
		{"empty SKU", "S", []Item{{"", 1, 1}}, ErrInvalidLine},
		{"untrimmed SKU", "S", []Item{{" A", 1, 1}}, ErrInvalidLine},
		{"repeated SKU", "S", []Item{valid, valid}, ErrDuplicateSKU},
		{"negative quantity", "S", []Item{{"A", -1, 1}}, ErrInvalidLine},
		{"zero price", "S", []Item{{"A", 1, 0}}, ErrInvalidLine},
		{"product overflow", "S", []Item{{"A", MaxInteger, MaxInteger}}, ErrInvalidLine},
		{"sum overflow", "S", []Item{{"A", 1, MaxInteger}, {"B", 1, 1}}, ErrInvalidLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Open(tc.supplier, tc.items); err != tc.want {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
	items := []Item{{"A", 1, MaxInteger - 1}, {"B", 1, 1}}
	plan, err := Open(" 名 ", items)
	items[0].UnitCents = 0
	if err != nil || plan.Header.Supplier != "名" || plan.Header.TotalCents != MaxInteger || plan.Header.Revision != 1 || plan.Add[0].UnitCents != MaxInteger-1 {
		t.Fatalf("max exact amount: %+v, %v", plan, err)
	}
}

func TestAmendFinalSnapshot(t *testing.T) {
	a, b := Line{"a", Item{"A", 2, 5}}, Line{"b", Item{"B", 1, 3}}
	h := Header{ID: "order", Supplier: "S", Revision: 2, Status: Draft, LineCount: 2, TotalCents: 13}
	order, err := Restore(h, []Line{a, b})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		changes Changes
		want    error
	}{
		{"no change", Changes{}, ErrNoChange},
		{"identical", Changes{Replace: []Line{a}}, ErrNoChange},
		{"foreign", Changes{Remove: []string{"x"}}, ErrLineScope},
		{"delete twice", Changes{Remove: []string{"a", "a"}}, ErrLineScope},
		{"replace twice", Changes{Replace: []Line{a, a}}, ErrLineScope},
		{"mixed targets", Changes{Remove: []string{"a"}, Replace: []Line{a}}, ErrLineScope},
		{"empty order", Changes{Remove: []string{"a", "b"}}, ErrInvalidOrder},
		{"duplicate retained", Changes{Replace: []Line{{"a", b.Item}}}, ErrDuplicateSKU},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := order.Amend(2, tc.changes); err != tc.want {
				t.Fatalf("got %v want %v", err, tc.want)
			}
		})
	}
	// Swapping SKUs is legal: uniqueness is defined on the final set.
	swap, err := order.Amend(2, Changes{Replace: []Line{{"a", b.Item}, {"b", a.Item}}})
	if err != nil || swap.Header.TotalCents != 13 || len(swap.Replace) != 2 {
		t.Fatalf("swap: %+v %v", swap, err)
	}
	plan, err := order.Amend(2, Changes{Replace: []Line{a}, Remove: []string{"b"}, Add: []Item{{"B", 3, 10}}})
	if err != nil || plan.Header.TotalCents != 40 || plan.Header.Revision != 3 || plan.Header.LineCount != 2 || len(plan.Replace) != 0 || order.header != h || order.lines["a"] != a.Item {
		t.Fatalf("sparse update mutated source or wrote unchanged row: %+v %v", plan, err)
	}
	if _, err := order.Amend(1, Changes{}); err != ErrRevision {
		t.Fatal(err)
	}
}

func TestRejectIncompleteOrFinalOrder(t *testing.T) {
	a, b := Line{"a", Item{"A", 1, 1}}, Line{"b", Item{"B", 1, 2}}
	h := Header{ID: "order", Supplier: "S", Revision: 1, Status: "approved", LineCount: 2, TotalCents: 3}
	for _, lines := range [][]Line{{a}, {a, a}, {a, {"", b.Item}}, {a, {"b", Item{"B", 2, 2}}}} {
		if _, err := Restore(h, lines); err != ErrIncomplete {
			t.Fatalf("accepted partial data %v", lines)
		}
	}
	o, err := Restore(h, []Line{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Amend(1, Changes{Remove: []string{"a"}}); err != ErrNotDraft {
		t.Fatalf("edited approved order: %v", err)
	}
	if err = o.CheckDraft(1); err != ErrNotDraft {
		t.Fatalf("discarded approved order: %v", err)
	}
}
