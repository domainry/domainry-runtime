// Package principalpolicy evaluates request-scoped Identity projections.
package principalpolicy

import (
	"strings"

	identitysdk "github.com/domainry/domainry-identity-sdk"
	identityevaluator "github.com/domainry/domainry-identity-sdk/authorization/evaluator"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

const usersResource = "identity.users"

// UserDirectoryScope limits which user labels a caller may read. Project
// permissions for assigning work are independent of directory visibility.
type UserDirectoryScope struct {
	self   string
	bundle *identitysdk.AccessBundle
	rows   identityevaluator.RecordFilter
}

// UserDirectory binds the SDK filter once per request, never to a role name.
func UserDirectory(p principalmodel.Principal) (UserDirectoryScope, bool) {
	if _, err := principalmodel.NewTenantQueryScope(p.TenantID); err != nil || !p.Known || strings.TrimSpace(p.UserID) == "" {
		return UserDirectoryScope{}, false
	}
	scope := UserDirectoryScope{self: p.UserID}
	b := p.AccessBundle
	if b == nil {
		return scope, true
	}
	if string(b.Subject.TenantID) != p.TenantID || string(b.Subject.SubjectID) != p.UserID ||
		string(b.AuthorizationRevision) != p.AuthorizationRevision {
		return UserDirectoryScope{}, false
	}
	rows, err := identityevaluator.CompileRecordFilter(*b, usersResource, "list", p.AuthorizationEvaluationTime())
	if err != nil {
		return UserDirectoryScope{}, false
	}
	if p.HasExactPermission(usersResource+".list") && (rows.Unrestricted || len(rows.Allow) > 0) {
		scope.bundle, scope.rows = b, rows
	}
	return scope, true
}

func (s UserDirectoryScope) CanListOthers() bool { return s.bundle != nil }

func (s UserDirectoryScope) CanLookup(id string) bool {
	return id != "" && id == strings.TrimSpace(id) && (id == s.self || s.CanListOthers())
}

// AllowsID applies the Identity owner and organization facts to each
// candidate. Missing organizations must never match an empty subject org.
func (s UserDirectoryScope) AllowsID(user identitysdk.User) bool {
	if !s.CanLookup(user.UserID) {
		return false
	}
	if user.UserID == s.self {
		return true
	}
	facts := directoryFacts(user)
	for _, deny := range s.rows.Deny {
		if matches, err := identityevaluator.EvaluatePredicate(deny, facts, s.bundle.Subject); err != nil || matches {
			return false
		}
	}
	allowed := s.rows.Unrestricted
	for _, allow := range s.rows.Allow {
		matches, err := identityevaluator.EvaluatePredicate(allow, facts, s.bundle.Subject)
		if err != nil {
			return false
		}
		allowed = allowed || matches
	}
	return allowed && s.readable(facts, "user_id")
}

// AllowsName additionally authorizes the display field. An ID-only
// reference can remain valid without disclosing a user's name.
func (s UserDirectoryScope) AllowsName(user identitysdk.User) bool {
	return s.AllowsID(user) && (user.UserID == s.self || s.readable(directoryFacts(user), "name"))
}

// Email search can disclose an address even though it is absent from the DTO.
func (s UserDirectoryScope) AllowsEmailSearch(user identitysdk.User) bool {
	return s.CanListOthers() && s.readable(directoryFacts(user), "email")
}

func directoryFacts(user identitysdk.User) identitysdk.ResourceFacts {
	facts := identitysdk.ResourceFacts{"owner_user_id": user.UserID, "user_id": user.UserID}
	if org := strings.TrimSpace(user.OrgID); org != "" {
		facts["owner_org_id"] = org
	}
	return facts
}

func (s UserDirectoryScope) readable(facts identitysdk.ResourceFacts, field string) bool {
	// The built-in directory supplies ID and name without business field
	// definitions. Respect any explicit field policy, including masking.
	for _, policy := range s.bundle.FieldPolicies {
		if (policy.Resource == usersResource || policy.Resource == "*") && (policy.Field == field || policy.Field == "*") {
			decision, err := identityevaluator.EvaluateField(*s.bundle, identityevaluator.FieldRequest{
				Resource: usersResource, Field: field, Action: "list",
			}, func(p identitysdk.Predicate) (bool, error) {
				return identityevaluator.EvaluatePredicate(p, facts, s.bundle.Subject)
			})
			return err == nil && decision.Effect == identitysdk.FieldEffectAllow
		}
	}
	return field == "name" || field == "user_id"
}
