// Package workorder owns technician assignment and completion rules.
package workorder

import (
	"errors"
	"strings"
	"unicode/utf8"
)

type Status string

const (
	Pending     Status = "pending"
	Assigned    Status = "assigned"
	Finished    Status = "finished"
	maxRevision        = 1<<53 - 1
)

var (
	ErrInvalid    = errors.New("invalid customer or equipment")
	ErrIncomplete = errors.New("invalid work order snapshot")
	ErrConflict   = errors.New("work order revision changed")
	ErrTransition = errors.New("work order cannot change state")
	ErrTechnician = errors.New("only the assigned technician may perform this operation")
)

type Order struct {
	Customer, Equipment, Technician string
	Status                          Status
	Revision                        int64
}

func validText(value string) bool {
	return value != "" && value == strings.TrimSpace(value) && utf8.RuneCountInString(value) <= 120
}

func Open(customer, equipment string) (Order, error) {
	if !validText(customer) || !validText(equipment) {
		return Order{}, ErrInvalid
	}
	return Order{Customer: customer, Equipment: equipment, Status: Pending, Revision: 1}, nil
}

func (o Order) Valid() bool {
	if !validText(o.Customer) || !validText(o.Equipment) || o.Revision < 1 || o.Revision > maxRevision {
		return false
	}
	switch o.Status {
	case Pending:
		return o.Technician == ""
	case Assigned, Finished:
		return o.Technician != "" && strings.TrimSpace(o.Technician) == o.Technician
	default:
		return false
	}
}

// Move returns a new version. Claim always assigns the authenticated actor,
// including when a different technician picks up a previously released order.
func (o Order) Move(target Status, revision int64, actor string) (Order, error) {
	if !o.Valid() {
		return Order{}, ErrIncomplete
	}
	if actor == "" || strings.TrimSpace(actor) != actor {
		return Order{}, ErrTechnician
	}
	if o.Revision != revision || o.Revision == maxRevision {
		return Order{}, ErrConflict
	}
	switch {
	case o.Status == Pending && target == Assigned:
		o.Technician = actor
	case o.Status == Assigned && (target == Pending || target == Finished):
		if actor != o.Technician {
			return Order{}, ErrTechnician
		}
		if target == Pending {
			o.Technician = ""
		}
	default:
		return Order{}, ErrTransition
	}
	o.Status = target
	o.Revision++
	return o, nil
}
