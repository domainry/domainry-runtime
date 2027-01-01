package stock

import (
	"context"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

func (b binding) Create(ctx context.Context, sku string, s domain.Stock) (string, error) {
	return recordop.Create(ctx, b.exec, stockObject, fields{
		"sku": sku, "initial": s.Initial, "received": s.Received, "available": s.Available, "held": s.Held, "consumed": s.Consumed, "unit_cents": s.UnitCents,
	})
}

func (b binding) adjust(ctx context.Context, h domain.Hold) error {
	from, to := "available", "held"
	if h.State != domain.Held {
		from, to = "held", "available"
	}
	if h.State == domain.Consumed {
		to = "consumed"
	}
	out, err := b.exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		ObjectKey: stockObject, RecordID: b.stockID, Operation: runtimeext.MutationConditionalUpdate,
		Predicates: []runtimeext.Predicate{{Field: from, Operator: "gte", Value: h.Quantity, ErrorCode: "stock.insufficient"}},
		Arithmetic: []runtimeext.Arithmetic{{Field: from, Operation: "decrement", Operand: h.Quantity}, {Field: to, Operation: "increment", Operand: h.Quantity}},
	})
	if err == nil && (!out.Applied || out.Record.ObjectKey != stockObject || out.Record.ID != b.stockID) {
		return domain.ErrInconsistent
	}
	return err
}

// Source identity includes the stock because the ledger is tenant-wide.
// A receipt replay here would disagree with the locked reservation snapshot,
// so fail closed instead of writing a second movement.
func (b binding) post(ctx context.Context, change domain.Change) (string, error) {
	return b.postValue(ctx, domain.Movement{Request: change.Hold.Request, State: change.Hold.State, At: change.At}, change.Amount)
}

func (b binding) postValue(ctx context.Context, m domain.Movement, amount string) (string, error) {
	key := string(m.State)
	bucket, direction := key, "increase"
	switch m.State {
	case domain.Held, domain.Consumed, domain.Received:
	case domain.Returned:
		// Returns are partial credits against the original shipment cost.
		bucket, direction = "consumed", "decrease"
	default:
		return "", domain.ErrInconsistent
	}
	entry, err := runtimeext.StageLedgerEntry(ctx, b.exec, runtimeext.LedgerEntryRequest{
		LedgerKey: ledger, SourceReference: b.stockID + "/" + m.Request, BusinessKey: key, EntryKind: "stock_" + key,
		Direction: direction, BalanceBucket: bucket, Amount: amount, Currency: "CNY", RuleVersion: "fixed-cost-v1", BusinessAt: m.At,
	})
	if err != nil {
		return "", err
	}
	if entry.EntryID == "" || entry.Replayed {
		return "", domain.ErrInconsistent
	}
	return entry.EntryID, nil
}

func (b binding) settleValue(ctx context.Context, change domain.Change) (string, string, error) {
	h := change.Hold
	reversal, err := runtimeext.StageLedgerReversal(ctx, b.exec, runtimeext.LedgerReversalRequest{
		LedgerKey: ledger, SourceReference: b.stockID + "/" + h.Request, BusinessKey: "unfreeze", OriginalEntryID: h.Entry, RuleVersion: "fixed-cost-v1", BusinessAt: change.At,
	})
	if err != nil {
		return "", "", err
	}
	if reversal.EntryID == "" || reversal.Replayed {
		return "", "", domain.ErrInconsistent
	}
	var cost string
	if h.State == domain.Consumed {
		cost, err = b.post(ctx, change)
	}
	return reversal.EntryID, cost, err
}

func (b binding) Apply(ctx context.Context, change domain.Change) (domain.Hold, error) {
	h := change.Hold
	if err := b.adjust(ctx, h); err != nil {
		return domain.Hold{}, err
	}
	var entry, cost string
	var err error
	if h.State == domain.Held {
		entry, err = b.post(ctx, change)
		if err != nil {
			return domain.Hold{}, err
		}
		h.Entry = entry
		h.ID, err = recordop.Create(ctx, b.exec, holdObject, fields{
			"stock": b.stockID, "request_no": h.Request, "quantity": h.Quantity, "reserved_by": h.Owner, "ttl_seconds": h.TTLSeconds,
			"expires_at": h.ExpiresAt.Format(time.RFC3339Nano), "state": string(h.State), "hold_entry": entry, "returned": 0,
		})
	} else {
		entry, cost, err = b.settleValue(ctx, change)
		if err != nil {
			return domain.Hold{}, err
		}
		err = recordop.UpdateIf(ctx, b.exec, holdObject, h.ID, fields{"state": string(h.State)}, recordop.Guard{
			Predicates: []runtimeext.Predicate{{Field: "state", Operator: "eq", Value: string(domain.Held), ErrorCode: "stock.already_settled"}},
		})
	}
	if err != nil {
		return domain.Hold{}, err
	}
	err = b.appendMovement(ctx, domain.Movement{Request: h.Request, State: h.State, Quantity: h.Quantity, Actor: b.actor, At: change.At, Entry: entry, CostEntry: cost})
	if err != nil {
		return domain.Hold{}, err
	}
	return h, nil
}

func (b binding) appendMovement(ctx context.Context, m domain.Movement) error {
	move := fields{"stock": b.stockID, "request_no": m.Request, "state": string(m.State), "quantity": m.Quantity, "actor": m.Actor, "business_at": m.At.Format(time.RFC3339Nano), "entry": m.Entry}
	if m.CostEntry != "" {
		move["cost_entry"] = m.CostEntry
	}
	if m.Source != "" {
		move["source_id"] = m.Source
	}
	_, err := recordop.Create(ctx, b.exec, moveObject, move)
	return err
}
