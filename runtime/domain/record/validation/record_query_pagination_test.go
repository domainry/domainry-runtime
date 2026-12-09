package validation

import (
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestRecordNormalizeListQueryPaginationContract(t *testing.T) {
	tests := []struct {
		name               string
		page, pageSize     int
		wantPage, wantSize int
	}{
		{name: "zero defaults", page: 0, pageSize: 0, wantPage: 1, wantSize: 25},
		{name: "negative defaults", page: -2, pageSize: -2, wantPage: 1, wantSize: 25},
		{name: "maximum retained", page: 2, pageSize: 200, wantPage: 2, wantSize: 200},
		{name: "oversize clamps", page: 2, pageSize: 201, wantPage: 2, wantSize: 200},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			query := RecordNormalizeListQuery(definitionmodel.ObjectSchema{Key: "lead"}, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(test.page, test.pageSize)})
			if query.Pagination.Number() != test.wantPage || query.Pagination.PageSize() != test.wantSize {
				t.Fatalf("pagination=(%d,%d) want=(%d,%d)", query.Pagination.Number(), query.Pagination.PageSize(), test.wantPage, test.wantSize)
			}
		})
	}
}
