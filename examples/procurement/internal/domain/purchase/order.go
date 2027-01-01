// Package purchase owns draft invariants. Quantities are whole units and
// prices are integer cents. No caller supplies totals or the parent link.
package purchase

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	OrderObject   = "purchase"
	QuoteObject   = "purchase_quote"
	LineObject    = "purchase_line"
	OpenAction    = "purchase.open_draft"
	AmendAction   = "purchase.amend_draft"
	DiscardAction = "purchase.discard_draft"
	Draft         = "draft"
	MaxLines      = 100
	// Exact across the JSON number boundary, including browser clients.
	MaxInteger int64 = 1<<53 - 1
)

var (
	ErrInvalidOrder = errors.New("invalid supplier or line count")
	ErrInvalidQuote = errors.New("invalid supplier quote")
	ErrInvalidLine  = errors.New("invalid SKU, quantity or price")
	ErrDuplicateSKU = errors.New("duplicate SKU")
	ErrLineScope    = errors.New("unknown or repeated purchase line")
	ErrNotDraft     = errors.New("only a draft can be modified")
	ErrRevision     = errors.New("purchase revision conflict")
	ErrIncomplete   = errors.New("inconsistent purchase snapshot")
	ErrNoChange     = errors.New("no changes to apply")
)

type Item struct {
	SKU       string `json:"sku"`
	Quantity  int64  `json:"quantity"`
	UnitCents int64  `json:"unit_cents"`
}

type Line struct {
	ID   string `json:"id"`
	Item Item   `json:"item"`
}

type Header struct {
	Contract   ContractReference
	QuoteID    string
	Applicant  string
	Rule       Rule
	ID         string
	Supplier   string
	Status     string
	Revision   int64
	LineCount  int
	TotalCents int64
}

type Order struct {
	header Header
	lines  map[string]Item
}

// Changes are explicit. Missing rows are preserved. A line can be touched
// at most once and its parent can never be reassigned by a draft edit.
type Changes struct {
	Add     []Item   `json:"add,omitempty"`
	Replace []Line   `json:"replace,omitempty"`
	Remove  []string `json:"remove,omitempty"`
}

// Plan contains only effective changes for one atomic Action.
type Plan struct {
	Header  Header
	Add     []Item
	Replace []Line
	Remove  []string
}

// Quote contains only the identity and supplier of an authorized document.
type Quote struct {
	ID       string
	Supplier string
}

func (h Header) canAttachQuote() bool {
	return h.ID == "" && h.Status == Draft && h.QuoteID == ""
}

func (h Header) hasValidSupplier() bool {
	return validSupplier(h.Supplier)
}

func (q Quote) matches(h Header) bool {
	return h.hasValidSupplier() && q.Supplier == h.Supplier && q.ID != "" && q.ID == strings.TrimSpace(q.ID)
}

func (p Plan) WithQuote(q Quote) (Plan, error) {
	if !p.Header.canAttachQuote() || !q.matches(p.Header) {
		return Plan{}, ErrInvalidQuote
	}
	p.Header.QuoteID = q.ID
	return p, nil
}

func validSupplier(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= 120
}

func Open(supplier string, items []Item) (Plan, error) {
	supplier = strings.TrimSpace(supplier)
	if !validSupplier(supplier) {
		return Plan{}, ErrInvalidOrder
	}
	order := Order{header: Header{Supplier: supplier, Status: Draft}}
	return order.plan(Changes{Add: items})
}

func (h Header) hasStoredRevision() bool {
	return h.ID != "" && h.Revision >= 1 && h.Revision <= MaxInteger
}

func (h Header) hasAllLines(count int) bool {
	return count == h.LineCount && count <= MaxLines
}

func Restore(header Header, lines []Line) (Order, error) {
	if !header.hasStoredRevision() || !header.hasValidSupplier() || header.Status == "" || !header.hasAllLines(len(lines)) {
		return Order{}, ErrIncomplete
	}
	o := Order{header: header, lines: make(map[string]Item, len(lines))}
	for _, line := range lines {
		if _, seen := o.lines[line.ID]; seen || line.ID == "" {
			return Order{}, ErrIncomplete
		}
		o.lines[line.ID] = line.Item
	}
	total, err := summarize(o.lines, nil)
	if err != nil || total != header.TotalCents {
		return Order{}, ErrIncomplete
	}
	return o, nil
}

func (o Order) CheckDraft(expected int64) error {
	if o.header.Status != Draft {
		return ErrNotDraft
	}
	if expected != o.header.Revision || expected < 1 {
		return ErrRevision
	}
	return nil
}

func (o Order) Amend(expected int64, changes Changes) (Plan, error) {
	if err := o.CheckDraft(expected); err != nil {
		return Plan{}, err
	}
	if expected >= MaxInteger {
		return Plan{}, ErrRevision
	}
	return o.plan(changes)
}

func (o Order) plan(changes Changes) (Plan, error) {
	if len(changes.Add) > MaxLines || len(changes.Replace)+len(changes.Remove) > MaxLines {
		return Plan{}, ErrInvalidOrder
	}
	result := Plan{Header: o.header}
	next := make(map[string]Item, len(o.lines))
	for id, item := range o.lines {
		next[id] = item
	}
	touched := make(map[string]bool)
	for _, id := range changes.Remove {
		if _, ok := next[id]; !ok {
			return Plan{}, ErrLineScope
		}
		delete(next, id)
		result.Remove = append(result.Remove, id)
	}
	for _, change := range changes.Replace {
		old, ok := next[change.ID]
		if !ok || touched[change.ID] {
			return Plan{}, ErrLineScope
		}
		touched[change.ID] = true
		if old == change.Item {
			continue
		}
		next[change.ID] = change.Item
		result.Replace = append(result.Replace, change)
	}
	total, err := summarize(next, changes.Add)
	if err != nil {
		return Plan{}, err
	}
	if len(changes.Add)+len(result.Replace)+len(result.Remove) == 0 {
		return Plan{}, ErrNoChange
	}
	result.Add = append([]Item(nil), changes.Add...)
	result.Header.TotalCents = total
	result.Header.LineCount = len(next) + len(result.Add)
	result.Header.Revision++
	return result, nil
}

func (i Item) validSKU() bool {
	return i.SKU != "" && strings.TrimSpace(i.SKU) == i.SKU && utf8.RuneCountInString(i.SKU) <= 64
}

func (i Item) fitsWithin(remainingCents int64) bool {
	return i.Quantity > 0 && i.UnitCents > 0 && i.Quantity <= remainingCents/i.UnitCents
}

func summarize(existing map[string]Item, add []Item) (int64, error) {
	count := len(existing) + len(add)
	if count < 1 || count > MaxLines {
		return 0, ErrInvalidOrder
	}
	seen := make(map[string]bool, count)
	var total int64
	include := func(item Item) error {
		if !item.validSKU() || !item.fitsWithin(MaxInteger-total) {
			return ErrInvalidLine
		}
		if seen[item.SKU] {
			return ErrDuplicateSKU
		}
		seen[item.SKU] = true
		total += item.Quantity * item.UnitCents
		return nil
	}
	for _, item := range existing {
		if err := include(item); err != nil {
			return 0, err
		}
	}
	for _, item := range add {
		if err := include(item); err != nil {
			return 0, err
		}
	}
	return total, nil
}
