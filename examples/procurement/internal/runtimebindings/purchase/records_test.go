package purchase

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	domain "github.com/domainry/domainry-runtime/examples/procurement/internal/domain/purchase"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
)

func TestIntegerRejectsLossyOrMissingFields(t *testing.T) {
	for _, v := range []any{nil, 0, -1, int64(-1), 1.25, math.NaN(), math.Inf(1), float64(domain.MaxInteger + 1), json.Number("1.01"), "1", int64(domain.MaxInteger + 1)} {
		if _, err := integer(v); err != domain.ErrIncomplete {
			t.Fatalf("accepted %v", v)
		}
	}
	for _, v := range []any{1, int64(1), float64(1), json.Number("1")} {
		if got, err := integer(v); err != nil || got != 1 {
			t.Fatalf("rejected %v", v)
		}
	}
}

type snapshot struct {
	lines  runtimeext.RecordQueryResult
	writes int
}

func (s *snapshot) QueryRecords(_ context.Context, q runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error) {
	if q.Operation == runtimeext.QueryGetForUpdate {
		return runtimeext.RecordQueryResult{Records: []runtimeext.Record{{ObjectKey: "purchase", ID: "p", Fields: map[string]any{"revision": 1, "status": "draft", "supplier": "S", "applicant": "u", "line_count": 1, "total_cents": 1}}}}, nil
	}
	return s.lines, nil
}
func (s *snapshot) ApplyRecordMutation(context.Context, runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	s.writes++
	return runtimeext.RecordMutationResult{}, nil
}

func TestOwnQuoteRequiresBoundScanEvidence(t *testing.T) {
	source := &snapshot{}
	record := runtimeext.Record{ObjectKey: domain.QuoteObject, ID: "q", Fields: map[string]any{
		"supplier": "S", "document": map[string]any{"file_id": "f", "content_sha256": "hash", "scan_receipt": "receipt"},
	}}
	source.lines.Records = []runtimeext.Record{record}
	want := runtimeext.UploadedFileInspection{FileID: "f", ObjectKey: domain.QuoteObject, FieldKey: "document"}
	valid := runtimeext.FileVerificationEvidence{FileID: "f", ObjectKey: domain.QuoteObject, FieldKey: "document", ContentSHA256: "hash", ScanReceipt: "receipt", Status: "clean"}
	evidence := valid
	b := binding{records: source, inspect: func(_ context.Context, request runtimeext.UploadedFileInspection) (runtimeext.FileVerificationEvidence, error) {
		if request != want {
			t.Fatalf("inspected another binding: %v", request)
		}
		return evidence, nil
	}}
	if q, err := b.OwnQuote(t.Context(), "q"); err != nil || q.ID != "q" || q.Supplier != "S" {
		t.Fatalf("missing authorized quote: %+v %v", q, err)
	}
	for _, invalidate := range []func(){
		func() { evidence.Status = "pending" },
		func() { evidence.ObjectKey = "purchase" },
		func() { evidence.FieldKey = "file" },
		func() { evidence.FileID = "foreign" },
		func() { evidence.ContentSHA256 = "tampered" },
		func() { evidence.ScanReceipt = "expired" },
	} {
		evidence = valid
		invalidate()
		if _, err := b.OwnQuote(t.Context(), "q"); err != domain.ErrInvalidQuote {
			t.Fatalf("accepted invalid scan evidence: %v", err)
		}
	}
	evidence = valid
	if _, err := b.OwnQuote(t.Context(), "other"); err != domain.ErrIncomplete {
		t.Fatal("accepted a different quote")
	}
	if source.writes != 0 {
		t.Fatal("file verification staged a mutation")
	}
}

func TestLoadRejectsIncompleteOrForeignRows(t *testing.T) {
	s := &snapshot{}
	b := binding{records: s, orderID: "p"}
	row := func(parent string) runtimeext.Record {
		return runtimeext.Record{ObjectKey: "purchase_line", ID: "l", Fields: map[string]any{"purchase": parent, "quantity": 1, "unit_cents": 1, "sku": "A"}}
	}
	s.lines = runtimeext.RecordQueryResult{Records: []runtimeext.Record{row("p")}}
	if _, err := b.LoadForUpdate(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []domain.Plan{
		{Header: domain.Header{ID: "p", Revision: 2}, Remove: []string{"l", "foreign"}},
		{Header: domain.Header{ID: "p", Revision: 2}, Remove: []string{"l"}, Replace: []domain.Line{{ID: "foreign"}}},
	} {
		if _, err := b.SaveDraft(t.Context(), bad); err != domain.ErrLineScope {
			t.Fatal(err)
		}
	}
	for _, result := range []runtimeext.RecordQueryResult{
		{}, {Records: []runtimeext.Record{row("other")}}, {Records: []runtimeext.Record{row("p")}, NextCursor: "more"},
	} {
		s.lines = result
		if _, err := b.LoadForUpdate(t.Context()); err != domain.ErrIncomplete {
			t.Fatal(err)
		}
		if err := b.DiscardDraft(t.Context()); err != domain.ErrIncomplete {
			t.Fatalf("stale authorization: %v", err)
		}
	}
	if s.writes != 0 {
		t.Fatalf("staged %d unverified writes", s.writes)
	}
}

type rejectedRule struct {
	snapshot
	err error
}

func (r *rejectedRule) ApplyRecordMutation(context.Context, runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	return runtimeext.RecordMutationResult{}, r.err
}

func TestRulePublicationMapsOnlyVersionCollisions(t *testing.T) {
	for _, tc := range []struct {
		code, field string
		conflict    bool
	}{
		{"backend.unique.field", "rule_version", true},
		{"backend.unique.field", "other", false},
		{"backend.action.effect_authority_denied", "rule_version", false},
	} {
		original := &runtimeext.BusinessError{Code: tc.code, Parameters: map[string]string{"field": tc.field}}
		b := binding{actor: "publisher", records: &rejectedRule{err: original}}
		err := b.AppendRule(t.Context(), domain.Rule{Version: 2, LimitCents: 800000})
		if tc.conflict && err != domain.ErrRuleVersion || !tc.conflict && err != original {
			t.Fatalf("%s %s: %v", tc.code, tc.field, err)
		}
	}
}
