package records

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
)

func TestParseListQueryNormalizesPaginationFiltersAndSort(t *testing.T) {
	r := httptest.NewRequest("GET", "/records?page=2&page_size=25&search=+needle+&filters=%7B%22status%22%3A%22open%22%7D&sort=-created_at,name+desc,priority:DESC,empty:", nil)
	query := mustParseListQuery(t, r)
	if query.Pagination.Number() != 2 || query.Pagination.PageSize() != 25 || query.Search != "needle" || query.Filters["status"] != "open" {
		t.Fatalf("query=%#v", query)
	}
	want := []recordmodel.RecordSortRule{
		{Field: "created_at", Direction: "desc"},
		{Field: "name", Direction: "desc"},
		{Field: "priority", Direction: "DESC"},
		{Field: "empty", Direction: ""},
	}
	if !reflect.DeepEqual(query.Sort, want) {
		t.Fatalf("sort=%#v want=%#v", query.Sort, want)
	}
}

func TestInvalidPaginationTextUsesRuntimeDefaults(t *testing.T) {
	raw := mustParseListQuery(t, httptest.NewRequest("GET", "/records?page=invalid&page_size=invalid", nil))
	query := recordvalidation.RecordNormalizeListQuery(definitionmodel.ObjectSchema{Key: "lead"}, raw)
	if query.Pagination.Number() != 1 || query.Pagination.PageSize() != 25 {
		t.Fatalf("pagination=(%d,%d)", query.Pagination.Number(), query.Pagination.PageSize())
	}
}

func TestParseListQueryIgnoresMalformedFiltersAndEmptySortItems(t *testing.T) {
	r := httptest.NewRequest("GET", "/records?filters=%7B&sort=+,+name,+", nil)
	query := mustParseListQuery(t, r)
	if len(query.Filters) != 0 || !reflect.DeepEqual(query.Sort, []recordmodel.RecordSortRule{{Field: "name", Direction: "asc"}}) {
		t.Fatalf("query=%#v", query)
	}
	if intQuery(" invalid ") != 0 || intQuery(" 7 ") != 7 {
		t.Fatal("integer parsing mismatch")
	}
	if got := splitQueryCSV(" one, , two "); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatalf("csv=%#v", got)
	}
}

func mustParseListQuery(t *testing.T, request *http.Request) recordmodel.RecordListQuery {
	t.Helper()
	query, err := parseListQuery(request)
	if err != nil {
		t.Fatal(err)
	}
	return query
}
