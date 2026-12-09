package records

import (
	"net/http/httptest"
	"testing"

	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
)

func TestListQueryParsesExplicitCursorMode(t *testing.T) {
	query := mustParseListQuery(t, httptest.NewRequest("GET", "/records/ticket?cursor=%20opaque-42%20&page_size=25&include_total=true&sort=name:desc", nil))
	if query.Pagination.Mode() != querypagemodel.ModeCursor || query.Pagination.CursorValue() != "opaque-42" || query.Pagination.PageSize() != 25 || !query.Pagination.WantsTotal() {
		t.Fatalf("cursor pagination=%+v", query.Pagination)
	}
	if len(query.Sort) != 1 || query.Sort[0].Field != "name" {
		t.Fatalf("sort regressed: %+v", query.Sort)
	}
	if _, err := parseListQuery(httptest.NewRequest("GET", "/records/ticket?page=2&cursor=opaque&page_size=25", nil)); err == nil {
		t.Fatal("mixed offset and cursor modes were accepted")
	}
}

func TestListQueryParsesSearchFields(t *testing.T) {
	query := mustParseListQuery(t, httptest.NewRequest("GET", "/records/patient?search=ali&search_fields=arabic_name,%20english_name", nil))
	if query.Search != "ali" {
		t.Fatalf("search regressed: %q", query.Search)
	}
	if len(query.SearchFields) != 2 || query.SearchFields[0] != "arabic_name" || query.SearchFields[1] != "english_name" {
		t.Fatalf("search_fields not parsed and trimmed: %#v", query.SearchFields)
	}
	plain := mustParseListQuery(t, httptest.NewRequest("GET", "/records/patient", nil))
	if len(plain.SearchFields) != 0 {
		t.Fatalf("absent search_fields must stay empty: %#v", plain.SearchFields)
	}
}
