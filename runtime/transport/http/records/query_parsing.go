package records

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	"github.com/domainry/domainry-runtime/runtime/platform/localization"
)

func parseListQuery(r *http.Request) (recordmodel.RecordListQuery, error) {
	values := r.URL.Query()
	pageValue, cursorValue := strings.TrimSpace(values.Get("page")), strings.TrimSpace(values.Get("cursor"))
	if pageValue != "" && cursorValue != "" {
		return recordmodel.RecordListQuery{}, fmt.Errorf("page and cursor pagination are mutually exclusive")
	}
	pagination := recordmodel.OffsetPage(intQuery(pageValue), intQuery(values.Get("page_size")))
	if cursorValue != "" {
		pagination = recordmodel.CursorPage(cursorValue, intQuery(values.Get("page_size")), strings.EqualFold(strings.TrimSpace(values.Get("include_total")), "true"))
	}
	query := recordmodel.RecordListQuery{
		Pagination: pagination,
		Search:     strings.TrimSpace(values.Get("search")),
		// search needs the fields it may match; without them the query field
		// policy sees an empty projection and refuses rather than widening the
		// listing, so `search` alone was unusable from HTTP. The policy filters
		// these to the object's queryable fields, so a caller cannot name one it
		// is not allowed to read.
		SearchFields:   splitQueryCSV(values.Get("search_fields")),
		Filters:        map[string]any{},
		Locale:         recordRequestLocale(r),
		FallbackLocale: recordFallbackLocale(r),
	}
	if filters := strings.TrimSpace(values.Get("filters")); filters != "" {
		_ = json.Unmarshal([]byte(filters), &query.Filters)
	}
	if sortValue := strings.TrimSpace(values.Get("sort")); sortValue != "" {
		query.Sort = parseSortQuery(sortValue)
	}
	return query, nil
}

func recordFallbackLocale(r *http.Request) string {
	if locale := strings.TrimSpace(r.URL.Query().Get("fallback_locale")); locale != "" {
		return locale
	}
	return localization.DefaultLocale
}

func recordRequestLocale(r *http.Request) string {
	// Explicit content locales are independent from the UI catalog.
	if locale := strings.TrimSpace(r.URL.Query().Get("locale")); locale != "" {
		return locale
	}
	for _, raw := range []string{r.Header.Get("X-Locale"), firstRecordAcceptLanguage(r.Header.Get("Accept-Language"))} {
		if locale := supportedRecordLocale(raw); locale != "" {
			return locale
		}
	}
	return localization.DefaultLocale
}

func firstRecordAcceptLanguage(value string) string {
	first := strings.TrimSpace(strings.Split(value, ",")[0])
	return strings.TrimSpace(strings.Split(first, ";")[0])
}

func supportedRecordLocale(value string) string {
	if strings.TrimSpace(value) == "" {
		return ""
	}
	value = localization.NormalizeLocale(value)
	for _, supported := range localization.SupportedLocales() {
		if value == supported {
			return value
		}
	}
	return localization.DefaultLocale
}

func intQuery(value string) int {
	parsed, _ := strconv.Atoi(strings.TrimSpace(value))
	return parsed
}

func parseSortQuery(value string) []recordmodel.RecordSortRule {
	rules := []recordmodel.RecordSortRule{}
	for _, item := range strings.Split(value, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		field := item
		direction := "asc"
		if strings.Contains(item, ":") {
			parts := strings.SplitN(item, ":", 2)
			field = strings.TrimSpace(parts[0])
			direction = strings.TrimSpace(parts[1])
		} else {
			parts := strings.Fields(item)
			field = strings.TrimSpace(strings.TrimPrefix(parts[0], "-"))
			if strings.HasPrefix(parts[0], "-") || (len(parts) > 1 && strings.EqualFold(parts[1], "desc")) {
				direction = "desc"
			}
		}
		rules = append(rules, recordmodel.RecordSortRule{Field: field, Direction: direction})
	}
	return rules
}

func splitQueryCSV(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			result = append(result, part)
		}
	}
	return result
}
