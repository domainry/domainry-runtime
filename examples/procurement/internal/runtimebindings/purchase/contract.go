package purchase

import (
	"context"
	"time"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

func (b *binding) AppendContract(ctx context.Context, v domain.ContractVersion, terms string) (string, error) {
	return recordop.Create(ctx, b.records, domain.ContractObject, map[string]any{
		"supplier": v.Key.Supplier, "contract_no": v.Key.Number, "edition": v.Edition,
		"valid_from": v.From.Format(time.RFC3339Nano), "valid_until": v.Until.Format(time.RFC3339Nano),
		"terms": terms, "published_by": b.actor, "published_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (b *binding) DisplayContract(ctx context.Context, s domain.ContractSelection) (domain.ContractVersion, string, error) {
	return b.contractAt(ctx, s, true)
}

func (b *binding) FindContract(ctx context.Context, s domain.ContractSelection) (domain.ContractVersion, error) {
	v, _, err := b.contractAt(ctx, s, false)
	return v, err
}

func (b *binding) contractAt(ctx context.Context, s domain.ContractSelection, display bool) (domain.ContractVersion, string, error) {
	at := s.At.Format(time.RFC3339Nano)
	q := runtimeext.RecordQuery{
		Operation: runtimeext.QueryList, ObjectKey: domain.ContractObject, Limit: 2,
		Filters: []runtimeext.Filter{
			{Field: "supplier", Operator: "eq", Value: s.Key.Supplier},
			{Field: "contract_no", Operator: "eq", Value: s.Key.Number},
			{Field: "valid_from", Operator: "lte", Value: at},
			{Field: "valid_until", Operator: "gt", Value: at},
		},
		Projection: []string{"supplier", "contract_no", "edition", "valid_from", "valid_until"},
	}
	if display {
		// Display enforces the caller's read scope and prevents storing contract
		// text in an idempotent receipt. Opening a draft never reads that text.
		q.Display = &runtimeext.RecordLocale{Locale: "zh-CN"}
		q.Projection = append(q.Projection, "terms")
	}
	rows, err := b.records.QueryRecords(ctx, q)
	if err != nil {
		return domain.ContractVersion{}, "", err
	}
	if len(rows.Records) == 0 && rows.NextCursor == "" {
		return domain.ContractVersion{}, "", domain.ErrNoContract
	}
	if len(rows.Records) != 1 || rows.NextCursor != "" {
		return domain.ContractVersion{}, "", domain.ErrContractSnapshot
	}
	row := rows.Records[0]
	field := func(k string) string { v, _ := row.Fields[k].(string); return v }
	key := domain.ContractKey{Supplier: field("supplier"), Number: field("contract_no")}
	v, err := domain.NewContractVersion(key, field("edition"), field("valid_from"), field("valid_until"))
	v.ID = row.ID
	if row.ObjectKey != domain.ContractObject || err != nil || !s.Matches(v) {
		return domain.ContractVersion{}, "", domain.ErrContractSnapshot
	}
	if display {
		return v, field("terms"), nil
	}
	return v, "", nil
}
