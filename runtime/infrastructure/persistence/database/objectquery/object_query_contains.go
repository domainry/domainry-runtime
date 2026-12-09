package objectquery

import (
	"fmt"

	"github.com/domainry/domainry-orm/query"
	querymodel "github.com/domainry/domainry-query-sdk/model"
	querypersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/query"
)

// Only qualified columns are rendered through this adapter; table resolution
// remains in the existing Runtime-owned, authorization-scoped report sources.
type reportPredicateRenderer struct{ objectQueryDialect }

func (r reportPredicateRenderer) Table(name string) string { return r.Identifier(name) }

func (e *objectQueryEmitter) containsExpression(expression querymodel.Expression) (string, error) {
	if len(expression.Arguments) != 2 {
		return "", fmt.Errorf("invalid bound report contains expression")
	}
	target, parameter := expression.Arguments[0], expression.Arguments[1]
	textField := target.Kind == "field" && target.Type == "text" && target.Alias != "" && target.FieldKey != ""
	textConcat := target.Kind == "function" && target.Name == "concat" && target.Type == "text"
	if (!textField && !textConcat) || parameter.Kind != "parameter" || parameter.Type != "text" {
		return "", fmt.Errorf("report contains requires a text field and declared text parameter")
	}
	value, exists := e.parameters[parameter.Name]
	if !exists {
		return "", fmt.Errorf("missing bound report parameter %s", parameter.Name)
	}
	// Preserve SQL three-valued logic, including NOT CONTAINS with NULL input.
	if value == nil {
		return "NULL", nil
	}
	literal, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("report contains parameter %s must be text", parameter.Name)
	}
	if textField {
		predicate := querypersistence.LiteralContainsPredicate(query.QualifiedColumn(target.Alias, target.FieldKey), literal)
		prepared, bound, err := query.PreparePredicate(reportPredicateRenderer{e.dialect}, predicate, len(*e.args))
		if err != nil {
			return "", err
		}
		*e.args = append(*e.args, bound...)
		return "(" + prepared + ")", nil
	}
	prepared, err := e.expression(target)
	if err != nil {
		return "", err
	}
	*e.args = append(*e.args, querypersistence.LiteralContainsPattern(literal))
	return "(" + prepared + " LIKE " + e.dialect.Placeholder(len(*e.args)) + " ESCAPE '~')", nil
}
