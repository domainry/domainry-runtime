package stock

import (
	"cmp"
	"context"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/inventory/internal/domain/stock"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

// All integral fields are non-negative. -1 represents a missing, masked
// or lossy value and is rejected when constructing the domain snapshot.
func integer(raw any) int64 {
	n, ok := recordop.Integer(raw)
	if !ok || n < 0 {
		return -1
	}
	return n
}

type fields map[string]any

func (f fields) text(k string) string { v, _ := f[k].(string); return v }
func (f fields) instant(k string) time.Time {
	v, _ := time.Parse(time.RFC3339Nano, f.text(k))
	return v.UTC()
}

func (b binding) LockStock(ctx context.Context) (domain.Stock, error) {
	return recordop.GetForUpdate(ctx, b.exec, stockObject, b.stockID, readStock)
}

func readStock(r runtimeext.Record) (domain.Stock, error) {
	f := fields(r.Fields)
	s := domain.Stock{
		SKU: f.text("sku"), Initial: integer(f["initial"]), Received: integer(f["received"]),
		Available: integer(f["available"]), Held: integer(f["held"]), Consumed: integer(f["consumed"]), UnitCents: integer(f["unit_cents"]),
	}
	if !s.Valid() || s.SKU == "" {
		return domain.Stock{}, domain.ErrInconsistent
	}
	return s, nil
}

func hold(r runtimeext.Record) (domain.Hold, error) {
	f := fields(r.Fields)
	h := domain.Hold{ID: r.ID, Request: f.text("request_no"), Owner: f.text("reserved_by"), Entry: f.text("hold_entry"), State: domain.State(f.text("state")), Quantity: integer(f["quantity"]), ExpiresAt: f.instant("expires_at"), TTLSeconds: integer(f["ttl_seconds"])}
	h.Returned = integer(f["returned"])
	if !h.Valid() {
		return domain.Hold{}, domain.ErrInconsistent
	}
	return h, nil
}

func (b binding) list(ctx context.Context, object, request, cursor string, state domain.State) (runtimeext.RecordQueryResult, error) {
	q := runtimeext.RecordQuery{Operation: runtimeext.QueryList, ObjectKey: object, Limit: 100, Cursor: cursor,
		Filters: []runtimeext.Filter{{Field: "stock", Operator: "eq", Value: b.stockID}}}
	if request != "" {
		q.Limit = 2
		q.Filters = append(q.Filters, runtimeext.Filter{Field: "request_no", Operator: "eq", Value: request})
	}
	if state != "" {
		q.Filters = append(q.Filters, runtimeext.Filter{Field: "state", Operator: "eq", Value: string(state)})
	}
	rows, err := b.exec.QueryRecords(ctx, q)
	if err != nil {
		return runtimeext.RecordQueryResult{}, err
	}
	for _, r := range rows.Records {
		if r.ObjectKey != object || r.ID == "" || r.Fields["stock"] != b.stockID ||
			request != "" && r.Fields["request_no"] != request || state != "" && r.Fields["state"] != string(state) {
			return runtimeext.RecordQueryResult{}, domain.ErrInconsistent
		}
	}
	return rows, nil
}

func (b binding) Lookup(ctx context.Context, request string) (*domain.Hold, error) {
	rows, err := b.list(ctx, holdObject, request, "", "")
	if err != nil {
		return nil, err
	}
	if rows.NextCursor != "" || len(rows.Records) > 1 {
		return nil, domain.ErrInconsistent
	}
	if len(rows.Records) == 0 {
		return nil, nil
	}
	h, err := hold(rows.Records[0])
	return &h, err
}

func movement(r runtimeext.Record) domain.Movement {
	f := fields(r.Fields)
	return domain.Movement{
		Request: f.text("request_no"), Source: f.text("source_id"), Actor: f.text("actor"),
		Entry: f.text("entry"), CostEntry: f.text("cost_entry"), State: domain.State(f.text("state")),
		Quantity: integer(f["quantity"]), At: f.instant("business_at"),
	}
}

func (b binding) LookupMovement(ctx context.Context, state domain.State, request string) (*domain.Movement, error) {
	rows, err := b.list(ctx, moveObject, request, "", state)
	if err != nil {
		return nil, err
	}
	if rows.NextCursor != "" || len(rows.Records) > 1 {
		return nil, domain.ErrInconsistent
	}
	if len(rows.Records) == 0 {
		return nil, nil
	}
	m := movement(rows.Records[0])
	return &m, nil
}

func (b binding) History(ctx context.Context, s domain.Stock) ([]domain.Hold, []domain.Movement, error) {
	var holds []domain.Hold
	var moves []domain.Movement
	for _, object := range []string{holdObject, moveObject} {
		cursor := ""
		seen := map[string]bool{}
		for {
			rows, err := b.list(ctx, object, "", cursor, "")
			if err != nil {
				return nil, nil, err
			}
			for _, r := range rows.Records {
				if object == holdObject {
					h, err := hold(r)
					if err != nil {
						return nil, nil, err
					}
					holds = append(holds, h)
					continue
				}
				m := movement(r)
				if m.State == domain.Received {
					line, err := b.Supply(ctx, m.Source, m.Request)
					if err != nil {
						return nil, nil, err
					}
					if !line.Matches(s, m) {
						return nil, nil, domain.ErrInconsistent
					}
				}
				moves = append(moves, m)
			}
			cursor = rows.NextCursor
			if cursor == "" {
				break
			}
			if seen[cursor] || len(rows.Records) == 0 {
				return nil, nil, domain.ErrInconsistent
			}
			seen[cursor] = true
		}
	}
	return holds, moves, nil
}

func (b binding) Balances(ctx context.Context) (domain.Balances, error) {
	balances, err := runtimeext.ReadLedgerBalance(ctx, b.exec, runtimeext.LedgerReadRequest{LedgerKey: ledger})
	if err != nil {
		return domain.Balances{}, err
	}
	return readBalances(b.stockID, balances)
}

func readBalances(stockID string, balances []runtimeext.LedgerBalance) (domain.Balances, error) {
	var out domain.Balances
	for _, balance := range balances {
		if balance.AccountID != stockID || balance.Currency != "CNY" || balance.Amount == "" {
			return domain.Balances{}, domain.ErrInconsistent
		}
		switch {
		case balance.Bucket == "held" && out.Held == "":
			out.Held = balance.Amount
		case balance.Bucket == "consumed" && out.Consumed == "":
			out.Consumed = balance.Amount
		case balance.Bucket == "received" && out.Received == "":
			out.Received = balance.Amount
		default:
			return domain.Balances{}, domain.ErrInconsistent
		}
	}
	out.Held = cmp.Or(out.Held, "0.00")
	out.Consumed = cmp.Or(out.Consumed, "0.00")
	return out, nil
}
