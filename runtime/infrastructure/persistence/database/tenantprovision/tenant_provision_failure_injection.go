package tenantprovision

import (
	"strings"

	tenantprovisionmodel "github.com/domainry/domainry-runtime/runtime/domain/tenantprovision/model"
)

const (
	FailureAfterTenant                     = "after_tenant"
	FailureAfterIdentityUser               = "after_identity_user"
	FailureAfterIdentityRole               = "after_identity_role"
	FailureAfterRoleAssignment             = "after_role_assignment"
	FailureAfterCredential                 = "after_credential"
	FailureAfterTenantConfiguration        = "after_tenant_configuration"
	FailureAfterApplicationBootstrapRecord = "after_application_bootstrap_record:"
	FailureAfterApplicationBootstrap       = "after_application_bootstrap"
	FailureAfterReceipt                    = "after_receipt"
)

type FailureInjector interface {
	Inject(string) error
}

type exactAcceptanceFailureInjector struct{ target string }

func NewAcceptanceFailureInjector(target string) FailureInjector {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	return exactAcceptanceFailureInjector{target: target}
}

func (injector exactAcceptanceFailureInjector) Inject(point string) error {
	if injector.target == point {
		return tenantprovisionmodel.ErrAcceptanceFailure
	}
	return nil
}
