package model

import "testing"

func TestRequestRequiresExactlyOneMode(t *testing.T) {
	if err := (Request{}).Validate(); err == nil {
		t.Fatal("empty pagination was accepted")
	}
	if err := (Request{Offset: &OffsetRequest{Page: 1, PageSize: 20}, Cursor: &CursorRequest{PageSize: 20}}).Validate(); err == nil {
		t.Fatal("mixed pagination modes were accepted")
	}
	if err := Offset(2, 20).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := Cursor(" next ", 20, false).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRequestAccessorsPreserveModeSemantics(t *testing.T) {
	offset := Offset(3, 25)
	if offset.Mode() != ModeOffset || offset.Number() != 3 || offset.PageSize() != 25 || !offset.WantsTotal() {
		t.Fatalf("offset=%#v", offset)
	}
	cursor := Cursor(" next ", 50, false)
	if cursor.Mode() != ModeCursor || cursor.Number() != 1 || cursor.PageSize() != 50 || cursor.CursorValue() != "next" || cursor.WantsTotal() {
		t.Fatalf("cursor=%#v", cursor)
	}
}
