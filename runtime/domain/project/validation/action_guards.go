package projectvalidation

import (
	"fmt"
	"strings"

	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	actionvalidation "github.com/domainry/domainry-runtime/runtime/domain/action/validation"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
)

var actionFieldPath = strings.NewReplacer(".", "/", "[", "/", "]", "")

func validateActionPayload(action definitionmodel.ActionSchema, objects []definitionmodel.ObjectSchema, add func(string, string, string)) {
	base := "/definitions/handlers/" + action.Key + "/"
	for _, issue := range actionvalidation.ActionPayloadFieldStructureIssues(action, objects) {
		path := actionFieldPath.Replace(issue.FieldPath)
		if key, ok := strings.CutPrefix(issue.FieldPath, "defaults."); ok {
			path = "defaults/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(key)
		}
		add("project_definition.handler_payload_invalid", base+path, issue.Params["reason"])
	}
}

func validateActionGuards(action definitionmodel.ActionSchema, object definitionmodel.ObjectSchema, add func(string, string, string)) {
	base := "/definitions/handlers/" + action.Key + "/"
	for _, issue := range actionvalidation.ActionValidateAssurancePolicy(action, []definitionmodel.ObjectSchema{object}) {
		path := actionFieldPath.Replace(issue.FieldPath)
		add("project_definition.handler_assurance_invalid", base+path, issue.Params["reason"])
	}
	if !actionpolicy.ActionIsRecordKind(action.Kind) {
		if len(action.Preconditions) > 0 {
			add("project_definition.handler_precondition_invalid", base+"preconditions", "preconditions require an invocation record")
		}
		if actionmodel.ActionApprovalRequired(action) {
			add("project_definition.handler_assurance_invalid", base+"assurance_policy", "approval requires an invocation record")
		}
		return
	}
	if policy := action.AssurancePolicy; policy.Requires(definitionmodel.ActionAssuranceMakerChecker) {
		for _, field := range object.Fields {
			if field.Key != strings.TrimSpace(policy.MakerField) || field.DisabledAt != "" {
				continue
			}
			if field.Type != "text" && field.Type != "user" && !(field.Type == "relation" && actionpolicy.ActionRelationTarget(field) == "identity_user") {
				add("project_definition.handler_assurance_invalid", base+"assurance_policy/maker_field", "maker_field must store a single user ID")
			}
		}
	}
	if len(action.Preconditions) == 0 {
		return
	}
	fields := make(map[string]bool, len(object.Fields))
	for _, field := range object.Fields {
		fields[field.Key] = field.DisabledAt == ""
	}
	for i, raw := range action.Preconditions {
		path := fmt.Sprintf("%spreconditions/%d", base, i)
		expr, err := actionvalidation.ActionParsePreconditionExpression(raw)
		if err != nil {
			add("project_definition.handler_precondition_invalid", path, err.Error())
			continue
		}
		for _, key := range []string{expr.Field, expr.ComparisonField()} {
			if key != "" && !fields[key] {
				add("project_definition.handler_precondition_invalid", path, fmt.Sprintf("unknown or disabled field %q on %q", key, object.Key))
			}
		}
	}
}
