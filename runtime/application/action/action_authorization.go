package action

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

func actionValidateInvocationAssurance(ctx context.Context, validate func(context.Context, actionmodel.ActionInvocation) (map[string]string, error), invocation actionmodel.ActionInvocation) (actionmodel.ActionInvocation, error) {
	// Only the validator attached to this invocation can attest to its grant.
	invocation.AssuranceEvidence = nil
	invocation.AssuranceValidated = false
	if validate == nil {
		return invocation, nil
	}
	evidence, err := validate(ctx, invocation)
	if err != nil {
		return invocation, err
	}
	invocation.AssuranceEvidence = evidence
	invocation.AssuranceValidated = true
	return invocation, nil
}

func actionAuthorizeQuery(principal principalmodel.Principal) error {
	if _, err := principalmodel.NewTenantQueryScope(principal.TenantID); !principal.Known || err != nil {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.tenant_scope_required", Err: err}
	}
	return nil
}

func actionAuthorizeCommand(principal principalmodel.Principal) error {
	if _, err := principalmodel.NewTenantCommandScope(principal.TenantID); !principal.Known || err != nil {
		return &apperror.AppError{Kind: apperror.KindForbidden, Code: "backend.tenant_scope_required", Err: err}
	}
	return nil
}

func actionSnapshotAuthorization(principal principalmodel.Principal) (principalmodel.Principal, error) {
	principal = principal.WithAuthorizationEvaluationTime(time.Now().UTC())
	if principal.AccessBundle == nil {
		return principal, nil
	}
	if err := principal.AccessBundle.Validate(principal.AuthorizationEvaluationTime()); err != nil {
		var identityErr *identitysdk.Error
		if errors.As(err, &identityErr) && identityErr.Code == "identity.access_bundle_expired" {
			return principal, apperror.New(apperror.KindForbidden, "auth.session_expired", err, nil)
		}
		return principal, apperror.New(apperror.KindForbidden, "auth.permission_denied", err, nil)
	}
	return principal, nil
}

// ActionAllowed evaluates the Identity-owned permission model at the Action
// application boundary instead of coupling the Action domain to Identity
// behavior packages.
func ActionAllowed(principal principalmodel.Principal, action definitionmodel.ActionSchema) bool {
	if !principal.Known {
		return false
	}
	return principal.HasExactPermission(strings.TrimSpace(action.Key))
}

// ActionPersistencePrincipal preserves an already-approved Action as the
// write authority for its own object. Record scope still applies; field
// permissions do not authorize or reject persistence.

func ActionPersistencePrincipal(principal principalmodel.Principal, action definitionmodel.ActionSchema, operation string) principalmodel.Principal {
	resourceKey, operationKey := definitionmodel.ActionPermissionSubject(action)
	objectKey := strings.TrimSpace(action.ObjectKey)
	operation = strings.TrimSpace(operation)
	if principal.AccessBundle != nil {
		bundle, err := identitysdk.DeriveExecutionAccess(*principal.AccessBundle, identitysdk.ExecutionGrant{
			Resource: identitysdk.ResourceType(objectKey), Action: identitysdk.Action(operation),
			SourceResource: identitysdk.ResourceType(resourceKey), SourceAction: identitysdk.Action(operationKey),
		}, principal.AuthorizationEvaluationTime())
		if err == nil {
			principal.AccessBundle = &bundle
		}
		return principal
	}
	if principal.SystemScope.Valid() {
		permission := objectKey + "." + operation
		if !principal.HasPermission(permission) {
			principal.SystemCapabilities = append(append([]string(nil), principal.SystemCapabilities...), permission)
		}
	}
	return principal
}
