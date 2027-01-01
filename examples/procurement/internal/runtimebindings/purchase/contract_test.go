package purchase

import (
	"context"
	"slices"
	"testing"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

type contractRows struct {
	snapshot
	query runtimeext.RecordQuery
}

func (c *contractRows) QueryRecords(_ context.Context, q runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error) {
	c.query = q
	return c.lines, nil
}

func TestContractReadBoundary(t *testing.T) {
	selection, err := domain.SelectContract("A", "C-17", "2027-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	row := runtimeext.Record{ObjectKey: domain.ContractObject, ID: "version1", Fields: map[string]any{
		"supplier": "A", "contract_no": "C-17", "edition": "winter", "valid_from": "2027-01-01T00:00:00Z", "valid_until": "2027-02-01T00:00:00Z", "terms": "private",
	}}
	source := &contractRows{}
	b := binding{records: source}
	for _, bad := range []runtimeext.RecordQueryResult{
		{Records: []runtimeext.Record{row, row}},
		{Records: []runtimeext.Record{row}, NextCursor: "more"},
		{Records: []runtimeext.Record{{ObjectKey: "foreign", ID: "id", Fields: row.Fields}}},
	} {
		source.lines = bad
		if _, err := b.FindContract(t.Context(), selection); err != domain.ErrContractSnapshot {
			t.Fatalf("accepted inconsistent result: %v", err)
		}
	}
	source.lines = runtimeext.RecordQueryResult{Records: []runtimeext.Record{row}}
	v, err := b.FindContract(t.Context(), selection)
	if err != nil || v.ID != row.ID || len(source.query.Projection) == 0 || slices.Contains(source.query.Projection, "terms") || source.query.Display != nil {
		t.Fatalf("excess access during order creation: %+v %v", source.query, err)
	}
	_, terms, err := b.DisplayContract(t.Context(), selection)
	if err != nil || terms != "private" || source.query.Display == nil || !slices.Contains(source.query.Projection, "terms") {
		t.Fatalf("unsafe display query: %+v %v", source.query, err)
	}
	row.Fields["supplier"] = "another"
	if _, terms, err := b.DisplayContract(t.Context(), selection); err != domain.ErrContractSnapshot || terms != "" {
		t.Fatal("leaked a foreign record")
	}
}
