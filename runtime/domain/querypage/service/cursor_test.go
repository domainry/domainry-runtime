package service

import (
	"reflect"
	"testing"

	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
)

func TestCursorRoundTripBindsQueryAndPreservesTypes(t *testing.T) {
	binding := struct{ Tenant, Subject, Query string }{"tenant-a", "user-a", "orders"}
	total := 42
	raw, err := EncodeCursor(binding, []any{"Ada", int64(7), nil, true}, &total)
	if err != nil {
		t.Fatal(err)
	}
	values, decodedTotal, err := DecodeCursor(raw, binding, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(values, []any{"Ada", int64(7), nil, true}) || decodedTotal == nil || *decodedTotal != total {
		t.Fatalf("decoded values=%#v total=%v", values, decodedTotal)
	}
	if _, _, err = DecodeCursor(raw, struct{ Tenant string }{"tenant-b"}, 4); err == nil {
		t.Fatal("cursor was accepted for a different binding")
	}
}

func TestCursorStateCarriesPositionAndRejectsUnsignedContinuationShape(t *testing.T) {
	binding := struct{ Tenant, Query string }{"tenant-a", "orders"}
	total := 9
	raw, err := EncodeCursorState(binding, CursorState{Values: []any{"Ada", int64(7)}, Total: &total, Position: 4})
	if err != nil {
		t.Fatal(err)
	}
	state, err := DecodeCursorState(raw, binding, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(state.Values, []any{"Ada", int64(7)}) || state.Total == nil || *state.Total != total || state.Position != 4 {
		t.Fatalf("state=%#v", state)
	}
	if _, err := EncodeCursorState(binding, CursorState{Position: -1}); err == nil {
		t.Fatal("negative cursor position was accepted")
	}
}

func TestKeysetPredicateSupportsDescendingAndNullsLast(t *testing.T) {
	predicate, err := KeysetPredicate([]querypagemodel.Sort{{Field: "name", Direction: "desc"}, {Field: "id", Direction: "asc"}}, []any{"M", int64(9)})
	if err != nil {
		t.Fatal(err)
	}
	if predicate.Operator != "or" || len(predicate.Children) != 2 {
		t.Fatalf("predicate=%#v", predicate)
	}
	first := predicate.Children[0]
	if first.Operator != "or" || first.Children[0].Operator != "lt" || first.Children[1].Operator != "is_null" {
		t.Fatalf("descending nulls-last branch=%#v", first)
	}
}
