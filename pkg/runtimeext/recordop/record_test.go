package recordop_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	"github.com/domainry/domainry-runtime/pkg/runtimeext/recordop"
)

type query func(context.Context, runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error)

func (q query) QueryRecords(ctx context.Context, in runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error) {
	return q(ctx, in)
}

type stage func(context.Context, runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error)

func (s stage) ApplyRecordMutation(ctx context.Context, in runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
	return s(ctx, in)
}

func TestGetForUpdateDecodesOnlyAnExactTarget(t *testing.T) {
	type snapshot struct{ ID string }
	want := runtimeext.Record{ObjectKey: "item", ID: "a"}
	calls := 0
	decode := func(r runtimeext.Record) (snapshot, error) { calls++; return snapshot{r.ID}, nil }
	var result runtimeext.RecordQueryResult
	var failure error
	reader := query(func(ctx context.Context, q runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error) {
		if ctx != t.Context() || q.ObjectKey != "item" || q.RecordID != "a" || q.Operation != runtimeext.QueryGetForUpdate {
			t.Fatalf("wrong request: %+v", q)
		}
		return result, failure
	})
	get := func() (snapshot, error) { return recordop.GetForUpdate(t.Context(), reader, "item", "a", decode) }
	for _, bad := range []runtimeext.RecordQueryResult{
		{}, {Records: []runtimeext.Record{want, want}}, {Records: []runtimeext.Record{want}, NextCursor: "more"},
		{Records: []runtimeext.Record{{ObjectKey: "item", ID: "b"}}}, {Records: []runtimeext.Record{{ObjectKey: "other", ID: "a"}}},
	} {
		result = bad
		if _, err := get(); err != recordop.ErrInvalidResult {
			t.Errorf("accepted %+v", result)
		}
	}
	failure = &runtimeext.BusinessError{Code: "item.denied", Class: runtimeext.BusinessErrorForbidden}
	if _, err := get(); err != failure || calls != 0 {
		t.Fatalf("changed denial or decoded invalid data: %v", err)
	}
	failure = nil
	result = runtimeext.RecordQueryResult{Records: []runtimeext.Record{want}}
	if got, err := get(); err != nil || got.ID != "a" || calls != 1 {
		t.Fatalf("decode: %+v %v", got, err)
	}
	decodeErr := errors.New("bad domain field")
	decode = func(runtimeext.Record) (snapshot, error) { return snapshot{}, decodeErr }
	if _, err := get(); err != decodeErr {
		t.Fatal(err)
	}
	if _, err := recordop.GetForUpdate(t.Context(), reader, "item", " ", decode); err != recordop.ErrInvalidRequest {
		t.Fatal(err)
	}
}

func TestGuardAndDeniedWrites(t *testing.T) {
	fields := map[string]any{"revision": int64(4)}
	ver := int64(8)
	p := runtimeext.Predicate{Field: "revision", Operator: "eq", Value: int64(3), ErrorCode: "item.conflict"}
	guard := recordop.Guard{ExpectedVersion: &ver, Predicates: []runtimeext.Predicate{p}}
	fail := &runtimeext.BusinessError{Code: "item.conflict", Class: runtimeext.BusinessErrorConflict}
	calls := 0
	writer := stage(func(ctx context.Context, m runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
		calls++
		if ctx != t.Context() || m.ObjectKey != "item" || m.Operation != runtimeext.MutationConditionalUpdate || m.RecordID != "a" || m.ExpectedVersion == nil || *m.ExpectedVersion != 8 || len(m.Predicates) != 1 || m.Predicates[0] != p || m.Fields["revision"] != int64(4) {
			t.Fatalf("lost precondition: %+v", m)
		}
		m.Fields["revision"] = 99
		m.Predicates[0].Field = "bad"
		*m.ExpectedVersion = 99
		return runtimeext.RecordMutationResult{}, fail
	})
	if err := recordop.UpdateIf(t.Context(), writer, "item", "a", fields, guard); err != fail || calls != 1 || ver != 8 || guard.Predicates[0] != p || fields["revision"] != int64(4) {
		t.Fatalf("lost conflict or mutated inputs: %v", err)
	}
	for _, g := range []recordop.Guard{{}, {ExpectedVersion: new(int64)}, {Predicates: []runtimeext.Predicate{{Field: "revision"}}}} {
		if err := recordop.UpdateIf(t.Context(), writer, "item", "a", fields, g); err != recordop.ErrInvalidRequest {
			t.Fatal(err)
		}
	}
	for _, f := range []map[string]any{nil, {"tenant_id": "other"}, {"owner_user_id": "other"}, {"": "a"}} {
		if _, err := recordop.Create(t.Context(), writer, "item", f); err != recordop.ErrInvalidRequest {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("unexpected write")
	}
}

func TestStagedRecordIdentity(t *testing.T) {
	result := runtimeext.RecordMutationResult{Record: runtimeext.Record{ObjectKey: "item", ID: "a"}}
	writer := stage(func(_ context.Context, _ runtimeext.RecordMutation) (runtimeext.RecordMutationResult, error) {
		return result, nil
	})
	fields := map[string]any{"state": "opened"}
	create := func() (string, error) { return recordop.Create(t.Context(), writer, "item", fields) }
	if _, err := create(); err != recordop.ErrInvalidResult {
		t.Fatal("accepted unapplied mutation")
	}
	result.Applied = true
	if id, err := create(); err != nil || id != "a" {
		t.Fatalf("create: %q %v", id, err)
	}
	guard := recordop.Guard{Predicates: []runtimeext.Predicate{{Field: "state", Operator: "eq", Value: "draft"}}}
	if err := recordop.UpdateIf(t.Context(), writer, "item", "b", fields, guard); err != recordop.ErrInvalidResult {
		t.Fatal("accepted foreign id")
	}
	result.Record.ObjectKey = "other"
	if _, err := create(); err != recordop.ErrInvalidResult {
		t.Fatal("accepted foreign object")
	}
}

func TestInteger(t *testing.T) {
	const max int64 = 1<<53 - 1
	for _, v := range []any{int(0), -max, max, float64(max), json.Number("-17")} {
		if _, ok := recordop.Integer(v); !ok {
			t.Fatalf("rejected %v", v)
		}
	}
	for _, v := range []any{nil, "1", true, 1.1, math.NaN(), math.Inf(-1), max + 1, -max - 1, float64(max + 1), json.Number("2.01"), json.Number("9223372036854775808")} {
		if _, ok := recordop.Integer(v); ok {
			t.Fatalf("accepted %v", v)
		}
	}
}
