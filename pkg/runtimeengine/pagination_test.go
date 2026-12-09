package runtimeengine

import (
	"testing"

	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
)

func TestPaginationConstructorsChooseExactlyOneMode(t *testing.T) {
	offset := OffsetPage(2, 25)
	if err := offset.Validate(); err != nil || offset.Mode() != querypagemodel.ModeOffset || offset.Number() != 2 || offset.PageSize() != 25 {
		t.Fatalf("offset pagination = %+v, err = %v", offset, err)
	}
	cursor := CursorPage("next", 10, true)
	if err := cursor.Validate(); err != nil || cursor.Mode() != querypagemodel.ModeCursor || cursor.CursorValue() != "next" || cursor.PageSize() != 10 || !cursor.WantsTotal() {
		t.Fatalf("cursor pagination = %+v, err = %v", cursor, err)
	}
}
