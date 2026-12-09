package record

import (
	"fmt"
	"strings"

	"github.com/domainry/domainry-orm/query"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	querypagemodel "github.com/domainry/domainry-runtime/runtime/domain/querypage/model"
	querypageservice "github.com/domainry/domainry-runtime/runtime/domain/querypage/service"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type recordCursorBinding struct {
	TenantID       string                              `json:"tenant_id"`
	ObjectKey      string                              `json:"object_key"`
	Subject        string                              `json:"subject"`
	PageSize       int                                 `json:"page_size"`
	Search         string                              `json:"search"`
	SearchFields   []string                            `json:"search_fields"`
	Filters        map[string]any                      `json:"filters"`
	Filter         *recordmodel.RecordFilterExpression `json:"filter"`
	Sort           []recordmodel.RecordSortRule        `json:"sort"`
	SelectFields   []string                            `json:"select_fields"`
	Locale         string                              `json:"locale"`
	FallbackLocale string                              `json:"fallback_locale"`
	Scope          *recordmodel.RecordScopeExpression  `json:"scope"`
}

func recordQueryCursorBinding(tenantID string, object definitionmodel.ObjectSchema, value recordmodel.RecordListQuery) recordCursorBinding {
	return recordCursorBinding{
		TenantID: tenantID, ObjectKey: object.Key, Subject: strings.TrimSpace(value.CursorSubject), PageSize: value.Pagination.PageSize(),
		Search: strings.TrimSpace(value.Search), SearchFields: append([]string(nil), value.SearchFields...), Filters: cloneRecordCursorMap(value.Filters),
		Filter: cloneRecordCursorFilter(value.FilterExpression), Sort: append([]recordmodel.RecordSortRule(nil), value.Sort...),
		SelectFields: append([]string(nil), value.SelectFields...), Locale: strings.TrimSpace(value.Locale), FallbackLocale: strings.TrimSpace(value.FallbackLocale),
		Scope: value.ScopeExpression,
	}
}

func cloneRecordCursorMap(source map[string]any) map[string]any {
	if source == nil {
		return nil
	}
	cloned := make(map[string]any, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func cloneRecordCursorFilter(source *recordmodel.RecordFilterExpression) *recordmodel.RecordFilterExpression {
	if source == nil {
		return nil
	}
	cloned := *source
	cloned.Values = append([]any(nil), source.Values...)
	cloned.Children = make([]recordmodel.RecordFilterExpression, len(source.Children))
	for index := range source.Children {
		child := cloneRecordCursorFilter(&source.Children[index])
		cloned.Children[index] = *child
	}
	return &cloned
}

func recordQuerySorts(value recordmodel.RecordListQuery) []querypagemodel.Sort {
	result := make([]querypagemodel.Sort, 0, len(value.Sort))
	for _, rule := range value.Sort {
		result = append(result, querypagemodel.Sort{Field: strings.TrimSpace(rule.Field), Direction: strings.ToLower(strings.TrimSpace(rule.Direction))})
	}
	return result
}

func decodeRecordQueryCursor(tenantID string, object definitionmodel.ObjectSchema, value recordmodel.RecordListQuery) ([]any, *int, int, error) {
	raw := value.Pagination.CursorValue()
	state, err := querypageservice.DecodeCursorState(raw, recordQueryCursorBinding(tenantID, object, value), len(value.Sort))
	if err != nil {
		return nil, nil, 0, fmt.Errorf("backend.record.pagination_cursor_invalid: %w", err)
	}
	if raw != "" && (state.Position <= 0 || state.Position%value.Pagination.PageSize() != 0) {
		return nil, nil, 0, fmt.Errorf("backend.record.pagination_cursor_invalid: invalid cursor position")
	}
	return state.Values, state.Total, state.Position, nil
}

func encodeRecordQueryCursor(tenantID string, object definitionmodel.ObjectSchema, value recordmodel.RecordListQuery, last recordmodel.Record, total *int, position int) (string, error) {
	values := make([]any, len(value.Sort))
	for index, rule := range value.Sort {
		if rule.Field == recordmodel.IDField {
			if last.ID < 1 {
				return "", fmt.Errorf("record cursor physical id is unavailable")
			}
			values[index] = last.ID
			continue
		}
		cursorValue, ok := last.QuerySortValues[rule.Field]
		if !ok {
			return "", fmt.Errorf("record cursor sort value %q is unavailable", rule.Field)
		}
		values[index] = cursorValue
	}
	return querypageservice.EncodeCursorState(recordQueryCursorBinding(tenantID, object, value), querypageservice.CursorState{Values: values, Total: total, Position: position})
}

func recordQueryCursorPredicate(tenantID string, object definitionmodel.ObjectSchema, value recordmodel.RecordListQuery, values []any) (query.Predicate, error) {
	predicate, err := querypageservice.KeysetPredicate(func() []querypagemodel.Sort {
		result := make([]querypagemodel.Sort, len(value.Sort))
		for index, rule := range value.Sort {
			result[index] = querypagemodel.Sort{Field: rule.Field, Direction: rule.Direction}
		}
		return result
	}(), values)
	if err != nil {
		return nil, err
	}
	return recordCursorSQLPredicate(tenantID, object, value, *predicate)
}

func recordCursorSQLPredicate(tenantID string, object definitionmodel.ObjectSchema, queryValue recordmodel.RecordListQuery, value querypagemodel.Predicate) (query.Predicate, error) {
	expression := recordLocalizedSortExpression(tenantID, object, queryValue, value.Field)
	switch value.Operator {
	case "eq":
		return query.EqualValue(expression, value.Value), nil
	case "gt":
		return query.GreaterThanExpression(expression, value.Value), nil
	case "lt":
		return query.LessThanValue(expression, value.Value), nil
	case "is_null":
		return query.IsNullExpression(expression), nil
	case "and", "or":
		children := make([]query.Predicate, len(value.Children))
		for index, child := range value.Children {
			prepared, err := recordCursorSQLPredicate(tenantID, object, queryValue, child)
			if err != nil {
				return nil, err
			}
			children[index] = prepared
		}
		if value.Operator == "and" {
			return query.And(children...), nil
		}
		return query.Or(children...), nil
	default:
		return nil, fmt.Errorf("unsupported record cursor operator %q", value.Operator)
	}
}

func recordCursorProjections(tenantID string, object definitionmodel.ObjectSchema, value recordmodel.RecordListQuery) ([]query.Projection, map[string]string) {
	projections := recordListProjections(object.Key, value.SelectFields)
	cursorColumns := make(map[string]string, len(value.Sort))
	for index, rule := range value.Sort {
		alias := fmt.Sprintf("__domainry_cursor_%d", index)
		projections = append(projections, query.ProjectAs(recordLocalizedSortExpression(tenantID, object, value, rule.Field), alias))
		cursorColumns[alias] = rule.Field
	}
	return projections, cursorColumns
}
