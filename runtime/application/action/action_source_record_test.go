package action

import (
	"context"
	"testing"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestActionApprovalRechecksLockedSource(t *testing.T) {
	for _, tc := range []struct {
		name       string
		version    any
		hash, want string
	}{
		{"unchanged", int64(4), "same", ""},
		{"revision advanced while waiting", int64(5), "same", "backend.action.assurance_approval_stale"},
		{"content changed while waiting", int64(4), "different", "backend.action.assurance_approval_stale"},
		{"missing version", nil, "same", "backend.action.assurance_approval_stale"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &actionUnitOfWorkStoreProbe{}
			u := &actionUnitOfWork{manager: NewActionUnitOfWorkManager(actionruntime.NewActionExecutionRuntime(store)), phases: newActionExecutionPhaseMachine()}
			defer u.rollBack(t.Context())
			p := principalmodel.Principal{Principal: identitysdk.Principal{Known: true, TenantID: "tenant", UserID: "actor"}}
			check := func(ctx context.Context, actor principalmodel.Principal, id string) {
				t.Helper()
				if ctx.Value(actionUnitOfWorkTransactionContextKey{}) != true || actor.UserID != p.UserID || id != "target" {
					t.Fatal("source and scope must use the invocation identity and transaction")
				}
			}
			e := businessActionExecution{
				action: definitionmodel.ActionSchema{Kind: runtimeext.HandlerKindRecordOperation, ObjectKey: "item",
					AssurancePolicy: &definitionmodel.ActionAssurancePolicy{RequiredMethods: []string{"workflow_approval"}, ApprovalVersionField: "revision", ApprovalHashField: "content_id"}},
				invocation: actionmodel.ActionInvocation{Principal: p, RecordID: "target", AssuranceValidated: true,
					AssuranceEvidence: map[string]string{"grant_id": "verified", "approval_version": "4", "approval_hash": "same"}},
				unitOfWork: u,
				dependencies: BusinessHandlerExecutionDependencies{
					GetRecordForUpdate: func(ctx context.Context, object, id string, actor principalmodel.Principal) (recordmodel.Record, error) {
						check(ctx, actor, id)
						if object != "item" {
							t.Fatal("wrong object")
						}
						return recordmodel.Record{RecordID: id, TenantID: p.TenantID, Data: map[string]any{"revision": tc.version, "content_id": tc.hash}}, nil
					},
					ActionScopeAllows: func(ctx context.Context, actor principalmodel.Principal, _ definitionmodel.ActionSchema, id string) (bool, error) {
						check(ctx, actor, id)
						return true, nil
					},
				},
			}
			err := e.checkSourceRecord(t.Context())
			if tc.want == "" && err != nil || tc.want != "" && apperror.CodeOf(err) != tc.want {
				t.Fatalf("locked approval check = %v, want %q", err, tc.want)
			}
			if u.phases.current() != runtimeext.ExecutionPhasePrewrite || store.beginTransactionCalls != 1 {
				t.Fatal("source validation must keep one transaction open in prewrite")
			}
		})
	}
}
