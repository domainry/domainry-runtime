package validation

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestProjectThresholdPreservesExactValuesAndScope(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "purchase", Fields: []definitionmodel.FieldSchema{{Key: "amount", Type: "currency", Config: map[string]any{"precision": 22, "scale": 2}}}}
	const limit = "9007199254740993.12"
	const denied = "backend.policy.threshold_permission_required"
	rule := definitionmodel.ThresholdPermission{Key: "high", Field: "amount", Operator: definitionmodel.CompareGT, Threshold: limit, Permission: "purchase.approve", Operations: []string{"update"}}
	catalog := func() ProjectPolicyCatalog {
		return NewProjectPolicyCatalog([]definitionmodel.RecordPolicySet{{ObjectKey: "purchase", ThresholdPermissions: []definitionmodel.ThresholdPermission{rule}}})
	}
	policies := catalog()
	rule.Operations[0] = "delete"
	row := recordmodel.Record{RecordID: "order", TenantID: "tenant", OwnerUserID: "owner"}
	change := row.PolicyChange("update", map[string]any{"amount": limit, "department": "old"}, map[string]any{"amount": nil, "department": "new"})
	actor := principalmodel.NewSystemPrincipal("worker", principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "purchase review"), "purchase.approve")
	validate := func(access RecordActionAccess) error {
		return policies.ValidateThresholds(t.Context(), obj, change, actor, access)
	}
	if err := validate(nil); err != nil {
		t.Fatalf("strict gt must exclude equality: %v", err)
	}
	change.Before["amount"] = "9007199254740993.13"
	if err := validate(nil); apperror.CodeOf(err) != denied || strings.Contains(fmt.Sprint(err, apperror.ParamsOf(err)), "9007199254740993") {
		t.Fatalf("missing authorizer or leaked amounts: %v", err)
	}
	for _, denyDepartment := range []string{"old", "new", "none"} {
		var checked []string
		err := validate(func(_ context.Context, p principalmodel.Principal, object definitionmodel.ObjectSchema, r recordmodel.Record, action string) (bool, error) {
			if action != "approve" || object.Key != "purchase" || r.RecordID != "order" || r.TenantID != "tenant" || r.OwnerUserID != "owner" || p.UserID != "worker" {
				t.Fatalf("scope data lost: %s %v", action, r)
			}
			dept := r.Data["department"].(string)
			checked = append(checked, dept)
			return dept != denyDepartment, nil
		})
		if denyDepartment == "none" {
			if err != nil || strings.Join(checked, ",") != "old,new" {
				t.Fatalf("both images required: %v, %v", checked, err)
			}
		} else if apperror.CodeOf(err) != denied {
			t.Fatalf("accepted scope change for %s: %v", denyDepartment, err)
		}
	}
	rule.Operator = definitionmodel.CompareGTE
	policies = catalog()
	change.Before["amount"] = limit
	if err := validate(nil); err != nil {
		t.Fatalf("delete-only rule blocked update: %v", err)
	}
	change.Operation = "delete"
	if err := validate(nil); apperror.CodeOf(err) != denied {
		t.Fatalf("gte missed equality: %v", err)
	}
}
