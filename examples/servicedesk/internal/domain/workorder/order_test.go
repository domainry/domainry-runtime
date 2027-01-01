package workorder

import (
	"strings"
	"testing"
)

func TestMoveKeepsThePriorOrderAndRequiresAnOwner(t *testing.T) {
	if _, err := Open("  ", "scanner"); err != ErrInvalid {
		t.Fatal(err)
	}
	if _, err := Open("shop", strings.Repeat("机", 121)); err != ErrInvalid {
		t.Fatal(err)
	}
	initial, err := Open("shop", "scanner")
	if err != nil {
		t.Fatal(err)
	}
	assigned, err := initial.Move(Assigned, 1, "alice")
	if err != nil || assigned.Technician != "alice" || assigned.Revision != 2 || initial.Status != Pending || initial.Technician != "" {
		t.Fatal(initial, assigned, err)
	}
	if _, err := assigned.Move(Finished, 2, "bob"); err != ErrTechnician {
		t.Fatal(err)
	}
	if _, err := assigned.Move(Pending, 1, "alice"); err != ErrConflict {
		t.Fatal(err)
	}
	if _, err := assigned.Move(Assigned, 2, "bob"); err != ErrTransition {
		t.Fatal(err)
	}
	assigned.Technician = ""
	if _, err := assigned.Move(Finished, 2, "alice"); err != ErrIncomplete {
		t.Fatal(err)
	}
	initial.Revision = maxRevision
	if _, err := initial.Move(Assigned, maxRevision, "alice"); err != ErrConflict {
		t.Fatal(err)
	}
}
