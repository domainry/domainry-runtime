package action

import (
	"testing"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
)

func TestBusinessActionExecutionProjectsTrustedBusinessResource(t *testing.T) {
	execution := &businessActionExecution{
		dependencies: BusinessHandlerExecutionDependencies{RuntimeInstanceID: "runtime-1", ApplicationKey: "app-1"},
		tenant:       runtimeext.Tenant{ID: "tenant-1"},
		principal:    runtimeext.Principal{UserID: "user-1", RoleKey: "buyer"},
		invocation: actionmodel.ActionInvocation{
			ObjectKey: "purchase_order", RecordID: "record-1",
		},
	}
	resource := execution.BusinessResource()
	if !resource.Valid() || resource.RuntimeID != "runtime-1" || resource.TenantID != "tenant-1" || resource.ApplicationID != "app-1" || resource.ActorID != "user-1" || resource.RoleKey != "buyer" || resource.ObjectKey != "purchase_order" || resource.RecordID != "record-1" {
		t.Fatalf("resource=%#v", resource)
	}
}
