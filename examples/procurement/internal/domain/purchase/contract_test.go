package purchase

import (
	"testing"
	"time"
)

func TestContractInstant(t *testing.T) {
	const date = "2027-01-01T00:00:00"
	for _, bad := range []string{"", date, date + ".0001Z", date + ".0000000001Z", date + "+24:00", date + "+01:60", date + ",001Z", "2027-02-29T00:00:00Z"} {
		if _, err := ContractInstant(bad); err != ErrInvalidInstant {
			t.Errorf("accepted %q", bad)
		}
	}
	local, err := ContractInstant(date + ".001000+08:00")
	if err != nil || local.Format(time.RFC3339Nano) != "2026-12-31T16:00:00.001Z" {
		t.Fatalf("normalized %v %v", local, err)
	}
}

func TestContractScopeAndBoundary(t *testing.T) {
	const start, end = "2027-01-01T00:00:00Z", "2027-07-01T00:00:00Z"
	selection, err := SelectContract("A", "C17", start)
	if err != nil {
		t.Fatal(err)
	}
	for _, span := range [][2]string{{start, start}, {end, start}} {
		if _, err := NewContractVersion(selection.Key, "edition", span[0], span[1]); err != ErrInvalidContract {
			t.Fatal(err)
		}
	}
	v, err := NewContractVersion(selection.Key, "edition", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if selection.Matches(v) {
		t.Fatal("unpublished edition")
	}
	v.ID = "id"
	if !selection.Matches(v) {
		t.Fatal("start excluded")
	}
	plan, err := Open("B", []Item{{"X", 1, 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = plan.WithContract(selection, v); err != ErrContractSnapshot {
		t.Fatal("wrong supplier attached")
	}
	selection.At = v.Until
	if selection.Matches(v) {
		t.Fatal("end included")
	}
}
