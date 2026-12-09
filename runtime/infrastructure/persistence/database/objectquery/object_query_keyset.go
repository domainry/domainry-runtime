package objectquery

import (
	"fmt"
	"strconv"
	"strings"

	querymodel "github.com/domainry/domainry-query-sdk/model"
)

const (
	objectQueryBaseCTE = "domainry_query_base"
	objectQueryPageCTE = "domainry_query_page"
)

// statementKeysetPage emits a bounded report page without OFFSET. Every
// published report plan already carries deterministic tie terms. The emitter
// projects those terms into an internal CTE and resumes with a lexicographic
// predicate over their last values.
func (e *objectQueryEmitter) statementKeysetPage(plan querymodel.Plan, ctes []string, after []any, position, pageSize int) (string, error) {
	if len(plan.Sources) == 0 || len(ctes) != len(plan.Sources) {
		return "", fmt.Errorf("invalid object query sources")
	}
	e.bindSources(plan)
	if position < 0 || pageSize < 1 || plan.Limit > 0 && position > plan.Limit {
		return "", fmt.Errorf("invalid object query keyset page")
	}
	if len(plan.OrderBy) == 0 || len(after) != 0 && len(after) != len(plan.OrderBy) {
		return "", fmt.Errorf("invalid object query keyset cursor")
	}

	visible := make([]string, 0, len(plan.Projections))
	baseColumns := make([]string, 0, len(plan.Projections)+len(plan.OrderBy))
	for _, projection := range plan.Projections {
		expression, err := e.expression(projection.Expression)
		if err != nil {
			return "", err
		}
		alias := e.dialect.Identifier(projection.Alias)
		visible = append(visible, alias)
		baseColumns = append(baseColumns, expression+" AS "+alias)
	}
	for index, order := range plan.OrderBy {
		expression, err := e.objectQueryKeysetOrderExpression(plan, order.Expression)
		if err != nil {
			return "", err
		}
		baseColumns = append(baseColumns, expression+" AS "+e.dialect.Identifier(objectQueryKeysetValueAlias(index)))
	}

	from, err := e.objectQueryKeysetFrom(plan)
	if err != nil {
		return "", err
	}
	baseBody := "SELECT " + strings.Join(baseColumns, ", ") + " FROM " + from
	if plan.Where != nil {
		value, expressionErr := e.expression(*plan.Where)
		if expressionErr != nil {
			return "", expressionErr
		}
		baseBody += " WHERE " + value
	}
	if len(plan.GroupBy) > 0 {
		values := make([]string, len(plan.GroupBy))
		for index, expression := range plan.GroupBy {
			value, expressionErr := e.expression(expression)
			if expressionErr != nil {
				return "", expressionErr
			}
			values[index] = value
		}
		baseBody += " GROUP BY " + strings.Join(values, ", ")
	}
	if plan.Having != nil {
		value, expressionErr := e.expression(*plan.Having)
		if expressionErr != nil {
			return "", expressionErr
		}
		baseBody += " HAVING " + value
	}

	baseRelation := e.dialect.Identifier(objectQueryBaseCTE)
	pageColumns := append([]string(nil), visible...)
	for index := range plan.OrderBy {
		valueAlias := e.dialect.Identifier(objectQueryKeysetValueAlias(index))
		pageColumns = append(pageColumns,
			"CASE WHEN "+valueAlias+" IS NULL THEN 1 ELSE 0 END AS "+e.dialect.Identifier(objectQueryKeysetNullAlias(index)),
			valueAlias,
		)
	}
	pageBody := "SELECT " + strings.Join(pageColumns, ", ") + " FROM " + baseRelation
	allCTEs := append(append([]string(nil), ctes...),
		baseRelation+" AS ("+baseBody+")",
		e.dialect.Identifier(objectQueryPageCTE)+" AS ("+pageBody+")",
	)
	outerColumns := append([]string(nil), visible...)
	for index := range plan.OrderBy {
		outerColumns = append(outerColumns, e.dialect.Identifier(objectQueryKeysetNullAlias(index)), e.dialect.Identifier(objectQueryKeysetValueAlias(index)))
	}
	// CTE names are statement-local identifiers, not physical relations and
	// therefore must not pass through the schema/table-prefix renderer.
	pageRelation := e.dialect.Identifier(objectQueryPageCTE)
	statement := "WITH " + strings.Join(allCTEs, ", ") + " SELECT " + strings.Join(outerColumns, ", ") + " FROM " + pageRelation
	if len(after) > 0 {
		predicate, predicateErr := e.objectQueryKeysetPredicate(plan.OrderBy, after)
		if predicateErr != nil {
			return "", predicateErr
		}
		statement += " WHERE " + predicate
	}
	orders := make([]string, 0, len(plan.OrderBy)*2)
	for index, order := range plan.OrderBy {
		direction := strings.ToUpper(order.Direction)
		orders = append(orders, e.dialect.Identifier(objectQueryKeysetNullAlias(index))+" ASC", e.dialect.Identifier(objectQueryKeysetValueAlias(index))+" "+direction)
	}
	statement += " ORDER BY " + strings.Join(orders, ", ")
	limit := pageSize + 1
	if plan.Limit > 0 {
		remaining := plan.Limit - position
		if limit > remaining {
			limit = remaining
		}
	}
	statement += " LIMIT " + strconv.Itoa(limit)
	return statement, nil
}

func (e *objectQueryEmitter) objectQueryKeysetFrom(plan querymodel.Plan) (string, error) {
	firstRelation := e.dialect.Identifier(objectQueryCTE(0))
	from := firstRelation + " " + e.dialect.Identifier(plan.Sources[0].Alias)
	for index, source := range plan.Sources[1:] {
		if source.JoinType == "exists" {
			continue
		}
		if source.On == nil {
			return "", fmt.Errorf("missing object query join condition")
		}
		on, err := e.expression(*source.On)
		if err != nil {
			return "", err
		}
		keyword := " JOIN "
		if source.JoinType == "left" {
			keyword = " LEFT JOIN "
		}
		relation := e.dialect.Identifier(objectQueryCTE(index + 1))
		from += keyword + relation + " " + e.dialect.Identifier(source.Alias) + " ON " + on
	}
	return from, nil
}

func (e *objectQueryEmitter) objectQueryKeysetOrderExpression(plan querymodel.Plan, expression querymodel.Expression) (string, error) {
	if expression.Kind == "result" {
		for _, projection := range plan.Projections {
			if projection.Alias == expression.Alias {
				return e.expression(projection.Expression)
			}
		}
		return "", fmt.Errorf("unknown report result order %s", expression.Alias)
	}
	return e.expression(expression)
}

func (e *objectQueryEmitter) objectQueryKeysetPredicate(orders []querymodel.Order, after []any) (string, error) {
	branches := make([]string, 0, len(orders)*2)
	for index, order := range orders {
		nullColumn := e.dialect.Identifier(objectQueryKeysetNullAlias(index))
		valueColumn := e.dialect.Identifier(objectQueryKeysetValueAlias(index))
		nullRank := 0
		if after[index] == nil {
			nullRank = 1
		}
		nullPrefix := e.objectQueryKeysetEqualityPrefix(after, index)
		branches = append(branches, objectQueryKeysetBranch(nullPrefix, nullColumn+" > "+e.objectQueryKeysetArgument(nullRank)))
		if after[index] == nil {
			continue
		}
		valuePrefix := e.objectQueryKeysetEqualityPrefix(after, index)
		valuePrefix = append(valuePrefix, nullColumn+" = "+e.objectQueryKeysetArgument(nullRank))
		operator := ">"
		if strings.EqualFold(order.Direction, "desc") {
			operator = "<"
		}
		branches = append(branches, objectQueryKeysetBranch(valuePrefix, valueColumn+" "+operator+" "+e.objectQueryKeysetArgument(after[index])))
	}
	if len(branches) == 0 {
		return "", fmt.Errorf("empty object query keyset cursor")
	}
	return "(" + strings.Join(branches, " OR ") + ")", nil
}

func (e *objectQueryEmitter) objectQueryKeysetEqualityPrefix(after []any, count int) []string {
	prefix := make([]string, 0, count*2)
	for index := 0; index < count; index++ {
		nullRank := 0
		if after[index] == nil {
			nullRank = 1
		}
		prefix = append(prefix, e.dialect.Identifier(objectQueryKeysetNullAlias(index))+" = "+e.objectQueryKeysetArgument(nullRank))
		if after[index] == nil {
			prefix = append(prefix, e.dialect.Identifier(objectQueryKeysetValueAlias(index))+" IS NULL")
		} else {
			prefix = append(prefix, e.dialect.Identifier(objectQueryKeysetValueAlias(index))+" = "+e.objectQueryKeysetArgument(after[index]))
		}
	}
	return prefix
}

func (e *objectQueryEmitter) objectQueryKeysetArgument(value any) string {
	*e.args = append(*e.args, value)
	return e.dialect.Placeholder(len(*e.args))
}

func objectQueryKeysetBranch(prefix []string, comparison string) string {
	conditions := append(append([]string(nil), prefix...), comparison)
	return "(" + strings.Join(conditions, " AND ") + ")"
}

func objectQueryKeysetNullAlias(index int) string  { return fmt.Sprintf("__cursor_null_%d", index) }
func objectQueryKeysetValueAlias(index int) string { return fmt.Sprintf("__cursor_value_%d", index) }
