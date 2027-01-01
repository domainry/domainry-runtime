package stock

import (
	"context"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

// Lock in the same parent-before-line order as the purchase actions. The
// caller can identify a line, but cannot set its quantity, SKU, or price.
func (b binding) Supply(ctx context.Context, purchase, line string) (domain.Supply, error) {
	if domain.ValidateRequest(purchase) != nil || domain.ValidateRequest(line) != nil {
		return domain.Supply{}, domain.ErrInvalid
	}
	status, err := recordop.GetForUpdate(ctx, b.exec, "purchase", purchase, func(r runtimeext.Record) (string, error) {
		return fields(r.Fields).text("status"), nil
	})
	if err != nil {
		return domain.Supply{}, err
	}
	if status != "approved" {
		return domain.Supply{}, domain.ErrApproval
	}
	return recordop.GetForUpdate(ctx, b.exec, "purchase_line", line, func(r runtimeext.Record) (domain.Supply, error) {
		f := fields(r.Fields)
		if f.text("purchase") != purchase {
			return domain.Supply{}, domain.ErrMismatch
		}
		return domain.Supply{
			Purchase: purchase, Line: r.ID, SKU: f.text("sku"),
			Quantity: integer(f["quantity"]), UnitCents: integer(f["unit_cents"]),
		}, nil
	})
}

func (b binding) SaveReceipt(ctx context.Context, s domain.Stock, next domain.Transfer) (string, error) {
	if next.Move.State != domain.Received {
		return "", domain.ErrInconsistent
	}
	guard := runtimeext.Predicate{Field: "received", Operator: "eq", Value: s.Received, ErrorCode: "stock.inconsistent"}
	return b.transfer(ctx, next, guard, "increment")
}

func (b binding) SaveReturn(ctx context.Context, h domain.Hold, next domain.Transfer) (string, error) {
	if next.Move.State != domain.Returned || next.Move.Source != h.Request {
		return "", domain.ErrInconsistent
	}
	err := recordop.UpdateIf(ctx, b.exec, holdObject, h.ID, fields{"returned": h.Returned + next.Move.Quantity}, recordop.Guard{
		Predicates: []runtimeext.Predicate{
			{Field: "state", Operator: "eq", Value: string(domain.Consumed), ErrorCode: "stock.already_settled"},
			{Field: "returned", Operator: "eq", Value: h.Returned, ErrorCode: "stock.return_exceeds_shipment"},
		},
	})
	if err != nil {
		return "", err
	}
	guard := runtimeext.Predicate{Field: "consumed", Operator: "gte", Value: next.Move.Quantity, ErrorCode: "stock.inconsistent"}
	return b.transfer(ctx, next, guard, "decrement")
}

func (b binding) transfer(ctx context.Context, next domain.Transfer, guard runtimeext.Predicate, operation string) (string, error) {
	m := next.Move
	out, err := b.exec.ApplyRecordMutation(ctx, runtimeext.RecordMutation{
		Operation: runtimeext.MutationConditionalUpdate, ObjectKey: stockObject, RecordID: b.stockID,
		Predicates: []runtimeext.Predicate{guard},
		Arithmetic: []runtimeext.Arithmetic{
			{Field: "available", Operation: "increment", Operand: m.Quantity},
			{Field: guard.Field, Operation: operation, Operand: m.Quantity},
		},
	})
	if err != nil {
		return "", err
	}
	if !out.Applied || out.Record.ObjectKey != stockObject || out.Record.ID != b.stockID {
		return "", domain.ErrInconsistent
	}
	m.Entry, err = b.postValue(ctx, m, next.Amount)
	if err != nil {
		return "", err
	}
	if err := b.appendMovement(ctx, m); err != nil {
		return "", err
	}
	return m.Entry, nil
}
