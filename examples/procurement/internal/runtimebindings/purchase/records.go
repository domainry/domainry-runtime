// Package purchase maps typed purchase operations to Runtime's authorized
// record APIs. The Runtime owns commit, rollback and idempotent replay.
package purchase

import (
	"context"
	"slices"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	handler "github.com/domainry/domainry-runtime/examples/procurement/internal/handlers/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

type records interface {
	recordop.Reader
	recordop.Writer
}

type binding struct {
	inspect  func(context.Context, runtimeext.UploadedFileInspection) (runtimeext.FileVerificationEvidence, error)
	actor    string
	records  records
	orderID  string
	loaded   []string
	revision int64
}

func integer(value any) (int64, error) {
	n, ok := recordop.Integer(value)
	if !ok || n < 1 || n > domain.MaxInteger {
		return 0, domain.ErrIncomplete
	}
	return n, nil
}

func readHeader(record runtimeext.Record) (domain.Header, error) {
	h := domain.Header{ID: record.ID}
	h.Applicant, _ = record.Fields["applicant"].(string)
	h.QuoteID, _ = record.Fields["quote"].(string)
	h.Contract.ID, _ = record.Fields["contract_version"].(string)
	delivery, _ := record.Fields["delivery_at"].(string)
	if h.Contract.ID != "" || delivery != "" {
		instant, err := domain.ContractInstant(delivery)
		if err != nil || h.Contract.ID == "" {
			return domain.Header{}, domain.ErrContractSnapshot
		}
		h.Contract.DeliveryAt = instant
	}
	h.Supplier, _ = record.Fields["supplier"].(string)
	h.Status, _ = record.Fields["status"].(string)
	count, err := integer(record.Fields["line_count"])
	if err != nil || count > domain.MaxLines || h.Status == "" || h.Applicant == "" {
		return domain.Header{}, domain.ErrIncomplete
	}
	h.LineCount = int(count)
	h.Revision, err = integer(record.Fields["revision"])
	if err != nil {
		return domain.Header{}, err
	}
	if h.Status != domain.Draft && h.Status != "deleted" {
		h.Rule, err = readRule(record.Fields)
		if err != nil {
			return domain.Header{}, err
		}
	}
	h.TotalCents, err = integer(record.Fields["total_cents"])
	return h, err
}

func readLine(record runtimeext.Record, orderID string) (domain.Line, error) {
	parent, _ := record.Fields["purchase"].(string)
	if record.ObjectKey != domain.LineObject || parent != orderID || record.ID == "" {
		return domain.Line{}, domain.ErrIncomplete
	}
	sku, _ := record.Fields["sku"].(string)
	q, err := integer(record.Fields["quantity"])
	if err != nil {
		return domain.Line{}, err
	}
	cents, err := integer(record.Fields["unit_cents"])
	if err != nil {
		return domain.Line{}, err
	}
	return domain.Line{ID: record.ID, Item: domain.Item{SKU: sku, Quantity: q, UnitCents: cents}}, nil
}

func (b *binding) LoadForUpdate(ctx context.Context) (domain.Order, error) {
	b.loaded, b.revision = nil, 0
	h, err := recordop.GetForUpdate(ctx, b.records, domain.OrderObject, b.orderID, readHeader)
	if err != nil {
		return domain.Order{}, err
	}
	rows, err := b.records.QueryRecords(ctx, runtimeext.RecordQuery{
		Operation: runtimeext.QueryList, ObjectKey: domain.LineObject, Limit: domain.MaxLines,
		Filters: []runtimeext.Filter{{Field: "purchase", Operator: "eq", Value: b.orderID}},
	})
	if err != nil {
		return domain.Order{}, err
	}
	// A truncated or partially authorized snapshot cannot drive a delete.
	if rows.NextCursor != "" || len(rows.Records) != h.LineCount {
		return domain.Order{}, domain.ErrIncomplete
	}
	lines := make([]domain.Line, 0, len(rows.Records))
	ids := make([]string, 0, len(rows.Records))
	for _, row := range rows.Records {
		line, err := readLine(row, b.orderID)
		if err != nil {
			return domain.Order{}, err
		}
		lines = append(lines, line)
		ids = append(ids, line.ID)
	}
	order, err := domain.Restore(h, lines)
	if err != nil {
		return domain.Order{}, err
	}
	slices.Sort(ids)
	b.loaded, b.revision = ids, h.Revision
	return order, nil
}

func (b *binding) changeExisting(ctx context.Context, m runtimeext.RecordMutation) error {
	result, err := b.records.ApplyRecordMutation(ctx, m)
	if err != nil {
		return err
	}
	if !result.Applied || m.RecordID == "" || result.Record.ObjectKey != m.ObjectKey || result.Record.ID != m.RecordID {
		return domain.ErrIncomplete
	}
	return nil
}

func itemFields(i domain.Item) map[string]any {
	return map[string]any{"sku": i.SKU, "quantity": i.Quantity, "unit_cents": i.UnitCents}
}

func totals(h domain.Header) map[string]any {
	return map[string]any{"line_count": h.LineCount, "total_cents": h.TotalCents, "revision": h.Revision}
}

// OwnQuote verifies the original uploader even when the action has permission
// to read a referenced record. No file bytes or scan receipts enter the plan.
func (b *binding) OwnQuote(ctx context.Context, id string) (domain.Quote, error) {
	result, err := b.records.QueryRecords(ctx, runtimeext.RecordQuery{
		Operation: runtimeext.QueryGet, ObjectKey: domain.QuoteObject, RecordID: id,
	})
	if err != nil {
		return domain.Quote{}, err
	}
	if len(result.Records) != 1 || result.NextCursor != "" || b.inspect == nil {
		return domain.Quote{}, domain.ErrIncomplete
	}
	row := result.Records[0]
	doc, _ := row.Fields["document"].(map[string]any)
	fileID, _ := doc["file_id"].(string)
	if row.ID != id || row.ObjectKey != domain.QuoteObject || fileID == "" {
		return domain.Quote{}, domain.ErrIncomplete
	}
	evidence, err := b.inspect(ctx, runtimeext.UploadedFileInspection{
		FileID: fileID, ObjectKey: domain.QuoteObject, FieldKey: "document",
	})
	if err != nil {
		return domain.Quote{}, err
	}
	if evidence.Status != "clean" || evidence.FileID != fileID || evidence.ObjectKey != domain.QuoteObject ||
		evidence.FieldKey != "document" || evidence.ContentSHA256 == "" || evidence.ContentSHA256 != doc["content_sha256"] ||
		evidence.ScanReceipt == "" || evidence.ScanReceipt != doc["scan_receipt"] {
		return domain.Quote{}, domain.ErrInvalidQuote
	}
	supplier, _ := row.Fields["supplier"].(string)
	return domain.Quote{ID: row.ID, Supplier: supplier}, nil
}

func (b *binding) CreateDraft(ctx context.Context, p domain.Plan) (handler.Receipt, error) {
	fields := totals(p.Header)
	fields["supplier"] = p.Header.Supplier
	fields["applicant"] = b.actor
	if p.Header.QuoteID != "" {
		fields["quote"] = p.Header.QuoteID
	}
	if contract := p.Header.Contract; contract.ID != "" {
		fields["contract_version"] = contract.ID
		fields["delivery_at"] = contract.DeliveryAt.Format(time.RFC3339Nano)
	}
	id, err := recordop.Create(ctx, b.records, domain.OrderObject, fields)
	if err != nil {
		return handler.Receipt{}, err
	}
	b.orderID = id
	return b.addLines(ctx, p)
}

func (b *binding) addLines(ctx context.Context, p domain.Plan) (handler.Receipt, error) {
	out := handler.Receipt{ID: b.orderID, ContractVersion: p.Header.Contract.ID, Revision: p.Header.Revision, LineCount: p.Header.LineCount, TotalCents: p.Header.TotalCents}
	for _, item := range p.Add {
		fields := itemFields(item)
		fields["purchase"] = b.orderID
		id, err := recordop.Create(ctx, b.records, domain.LineObject, fields)
		if err != nil {
			return handler.Receipt{}, err
		}
		out.AddedIDs = append(out.AddedIDs, id)
	}
	return out, nil
}

func (b *binding) removeLines(ctx context.Context, ids []string) error {
	for _, id := range ids {
		if err := b.changeExisting(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationDelete, ObjectKey: domain.LineObject, RecordID: id}); err != nil {
			return err
		}
	}
	return nil
}

func (b *binding) SaveDraft(ctx context.Context, p domain.Plan) (handler.Receipt, error) {
	if p.Header.ID != b.orderID || b.revision == 0 || p.Header.Revision != b.revision+1 {
		return handler.Receipt{}, domain.ErrRevision
	}
	// Cross-check targets against this execution's authorized snapshot
	// before staging any mutation, even for a plan from another caller.
	for _, id := range p.Remove {
		if _, found := slices.BinarySearch(b.loaded, id); !found {
			return handler.Receipt{}, domain.ErrLineScope
		}
	}
	for _, change := range p.Replace {
		if _, found := slices.BinarySearch(b.loaded, change.ID); !found {
			return handler.Receipt{}, domain.ErrLineScope
		}
	}
	if err := b.removeLines(ctx, p.Remove); err != nil {
		return handler.Receipt{}, err
	}
	for _, change := range p.Replace {
		if err := b.changeExisting(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationUpdate, ObjectKey: domain.LineObject, RecordID: change.ID, Fields: itemFields(change.Item)}); err != nil {
			return handler.Receipt{}, err
		}
	}
	out, err := b.addLines(ctx, p)
	if err != nil {
		return handler.Receipt{}, err
	}
	if err = b.updateHeader(ctx, domain.Draft, totals(p.Header)); err != nil {
		return handler.Receipt{}, err
	}
	return out, nil
}

func (b *binding) updateHeader(ctx context.Context, status string, fields map[string]any) error {
	return recordop.UpdateIf(ctx, b.records, domain.OrderObject, b.orderID, fields, recordop.Guard{
		Predicates: []runtimeext.Predicate{
			{Field: "revision", Operator: "eq", Value: b.revision, ErrorCode: "purchase.revision_conflict"},
			{Field: "status", Operator: "eq", Value: status, ErrorCode: "purchase.revision_conflict"},
		},
	})
}

func (b *binding) DiscardDraft(ctx context.Context) error {
	if b.revision == 0 || len(b.loaded) == 0 {
		return domain.ErrIncomplete
	}
	if err := b.removeLines(ctx, b.loaded); err != nil {
		return err
	}
	return b.changeExisting(ctx, runtimeext.RecordMutation{Operation: runtimeext.MutationDelete, ObjectKey: domain.OrderObject, RecordID: b.orderID})
}
