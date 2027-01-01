package purchase

import "testing"

func TestRuleChangeAndDecision(t *testing.T) {
	var empty Rule
	first, err := empty.Next(0, 500000)
	if err != nil || !first.Valid() {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		expected, limit int64
		want            error
	}{
		{0, 800000, ErrRuleVersion}, {1, 500000, ErrNoChange}, {1, 0, ErrInvalidRule}, {1, MaxInteger + 1, ErrInvalidRule},
	} {
		if _, err := first.Next(tc.expected, tc.limit); err != tc.want {
			t.Errorf("got %v want %v", err, tc.want)
		}
	}
	order, err := Restore(Header{ID: "A", Applicant: "buyer", Status: Draft, Supplier: "S", Revision: 1, LineCount: 1, TotalCents: 600000}, []Line{{"L", Item{"X", 1, 600000}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = order.Submit(1, "other", first); err != ErrNotApplicant {
		t.Fatal(err)
	}
	if _, err = order.Submit(1, "buyer", empty); err != ErrNoRule {
		t.Fatal(err)
	}
	d, err := order.Submit(1, "buyer", first)
	if err != nil || d.To != PendingManager || d.Rule != first || d.Revision != 2 {
		t.Fatalf("decision: %+v, %v", d, err)
	}
	order.header.Status = d.To
	order.header.Revision = d.Revision
	order.header.Rule = first
	if _, err = order.Approve(2, "buyer", PendingManager); err != ErrSelfApproval {
		t.Fatal(err)
	}
	if _, err = order.Approve(2, "other", PendingReview); err != ErrWrongApprover {
		t.Fatal(err)
	}
	if _, err = order.Approve(2, "other", PendingManager); err != nil {
		t.Fatal(err)
	}
	// A persisted route inconsistent with the pinned threshold must fail closed.
	order.header.Rule, err = first.Next(1, 800000)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = order.Approve(2, "other", PendingManager); err != ErrIncomplete {
		t.Fatal(err)
	}
}
