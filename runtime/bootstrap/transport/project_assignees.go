package transport

import (
	"context"

	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	principalpolicy "github.com/domainry/domainry-runtime/runtime/domain/principal/policy"
)

// taskDirectory is created from the current request. A name-only projection
// cannot establish organization membership or current account state.
type taskDirectory struct {
	scope    principalpolicy.UserDirectoryScope
	users    identitysdk.Projection
	tenantID string
	self     string
}

func activeAssignee(user identitysdk.User) bool {
	return user.Status == identitysdk.UserStatusActive && user.AccountType == "human"
}

func (d taskDirectory) lookup(ctx context.Context, id string) (identitysdk.User, bool, error) {
	if !d.scope.CanLookup(id) {
		return identitysdk.User{}, false, nil
	}
	user, found, err := d.users.FindUser(requestcontext.WithTenantID(ctx, d.tenantID), identitysdk.UserLookup{UserID: identitysdk.SubjectID(id)})
	if err != nil {
		return identitysdk.User{}, false, runtimeengine.NewError(runtimeengine.ErrorUnavailable, "backend.task.assignee_lookup_failed", nil, err)
	}
	if !found || user.UserID != id || !d.scope.AllowsName(user) {
		return identitysdk.User{}, false, nil
	}
	return user, true, nil
}

// A nil selection lists candidates. Single lookups avoid the full directory,
// while a batch reads the projection once without copying entire user rows.
func (d taskDirectory) eachCandidate(ctx context.Context, selected map[string]bool, visit func(identitysdk.User)) error {
	one := func(id string) error {
		user, found, err := d.lookup(ctx, id)
		if found && activeAssignee(user) {
			visit(user)
		}
		return err
	}
	if len(selected) == 1 {
		for id := range selected {
			return one(id)
		}
	}
	if !d.scope.CanListOthers() {
		if selected == nil || selected[d.self] {
			return one(d.self)
		}
		return nil
	}
	users, err := d.users.ListUsers(requestcontext.WithTenantID(ctx, d.tenantID), identitysdk.ProjectionQuery{})
	if err != nil {
		return runtimeengine.NewError(runtimeengine.ErrorUnavailable, "backend.task.assignee_lookup_failed", nil, err)
	}
	for _, user := range users {
		if (selected == nil || selected[user.UserID]) && activeAssignee(user) && d.scope.AllowsName(user) {
			visit(user)
		}
	}
	return nil
}
