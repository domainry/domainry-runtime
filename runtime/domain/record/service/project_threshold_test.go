package service

import (
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestSystemThresholdRequiresExplicitAuthority(t *testing.T) {
	obj := definitionmodel.ObjectSchema{Key: "request", Fields: []definitionmodel.FieldSchema{{Key: "units", Type: "integer"}}}
	query := NewRecordQueryPolicyDomainService(RecordQueryPolicyDependencies{})
	validator := NewRecordValidationDomainService(RecordValidationDependencies{
		CanAccessAction: query.CanAccessRecordAction,
		ProjectPolicies: []definitionmodel.RecordPolicySet{{ObjectKey: "request", ThresholdPermissions: []definitionmodel.ThresholdPermission{{
			Key: "bulk", Field: "units", Operator: definitionmodel.CompareGT, Threshold: "9007199254740992", Permission: "request.approve",
		}}}},
	})
	change := recordmodel.Record{TenantID: "tenant-a"}.PolicyChange("update", nil, map[string]any{"units": int64(9007199254740993)})
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "scheduled order")
	for _, tc := range []struct {
		key     string
		allowed bool
	}{
		{"request.update", false}, {"request.*", false}, {"other.approve", false}, {"request.approve", true},
	} {
		actor := principalmodel.NewSystemPrincipal("scheduler", scope, tc.key)
		err := validator.ValidateDomainPolicies(t.Context(), obj, change, actor)
		if (err == nil) != tc.allowed || err != nil && apperror.CodeOf(err) != "backend.policy.threshold_permission_required" {
			t.Errorf("system capability %q got %v", tc.key, err)
		}
	}
}
