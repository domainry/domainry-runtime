package transport

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-runtime/pkg/runtimeengine"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	accessfixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type assigneeProjection struct {
	transportIdentityProjectionStub
	t     *testing.T
	users []identitysdk.User
	lists int
}

func (p *assigneeProjection) ListUsers(ctx context.Context, _ identitysdk.ProjectionQuery) ([]identitysdk.User, error) {
	p.lists++
	if requestcontext.TenantID(ctx) != "tenant-a" {
		p.t.Fatal("directory list did not use the authenticated tenant")
	}
	return p.users, nil
}

func (p *assigneeProjection) FindUser(ctx context.Context, query identitysdk.UserLookup) (identitysdk.User, bool, error) {
	if requestcontext.TenantID(ctx) != "tenant-a" {
		p.t.Fatal("directory lookup did not use the authenticated tenant")
	}
	for _, u := range p.users {
		if u.UserID == string(query.UserID) {
			return u, true, nil
		}
	}
	return identitysdk.User{}, false, nil
}

func (p *assigneeProjection) ResolveDisplayNames(context.Context, identitysdk.DisplayNameQuery) (identitysdk.DisplayNameResult, error) {
	// Display names alone carry neither the organization nor the account state.
	var result identitysdk.DisplayNameResult
	for _, u := range p.users {
		result.Users = append(result.Users, identitysdk.DisplayName{ID: u.UserID, Name: u.Name})
	}
	return result, nil
}

func assigneeDirectory(t *testing.T, actor *principalmodel.Principal) (runtimeengine.TaskAssigneeDirectory, *assigneeProjection) {
	t.Helper()
	users := &assigneeProjection{t: t, users: []identitysdk.User{
		{UserID: "c", OrgID: "west", Name: "Carol", Status: "active", AccountType: "human"},
		{UserID: "b", OrgID: "east", Name: "Bo", Email: "private@example.com", Status: "active", AccountType: "human"},
		{UserID: "a", OrgID: "east", Name: "Amal", Status: "active", AccountType: "human"},
		{UserID: "d", OrgID: "east", Name: "Dani", Status: "disabled", AccountType: "human"},
		{UserID: "e", OrgID: "east", Name: "Worker", Status: "active", AccountType: "service"},
	}}
	engine := newProjectEngine(nil, nil, nil, nil, nil, nil, nil, users, nil, "", func(context.Context) (principalmodel.Principal, bool) {
		return *actor, true
	})
	return engine.(runtimeengine.TaskAssigneeDirectory), users
}

func assigneeActor(role string, scope identitysdk.DataScope) principalmodel.Principal {
	actor := principalmodel.NewPrincipalFromIdentity(identitysdk.Principal{
		Known: true, TenantID: "tenant-a", UserID: "a", OrgID: "east", ReportingScopeUserIDs: []string{"c"},
	}, "")
	spec := accessfixture.Bundle{Key: role}
	if scope != "" {
		spec.Permissions = []string{"identity.users.list"}
		spec.DataPolicies = accessfixture.DataPoliciesForPermissions(spec.Permissions, scope)
	}
	return accessfixture.Attach(actor, spec)
}

func TestProjectTaskAssigneeDirectoryUsesCurrentIdentityScope(t *testing.T) {
	for _, tc := range []struct {
		role  string
		scope identitysdk.DataScope
		want  []string
	}{
		{"sales_manager", "", []string{"a"}},
		{"tenant_admin", "", []string{"a"}},
		{"coordinator", identitysdk.DataScopeOrg, []string{"a", "b"}},
		{"tenant_admin", identitysdk.DataScopeOwner, []string{"a"}},
		{"dispatcher", identitysdk.DataScopeAll, []string{"a", "b", "c"}},
	} {
		t.Run(tc.role+"/"+string(tc.scope), func(t *testing.T) {
			actor := assigneeActor(tc.role, tc.scope)
			directory, projection := assigneeDirectory(t, &actor)
			ctx := requestcontext.WithTenantID(t.Context(), "other")
			page, err := directory.ListTaskAssignees(ctx, runtimeengine.TaskAssigneeQuery{})
			if err != nil || page.Total != len(tc.want) || len(page.Items) != page.Total {
				t.Fatalf("candidates = %+v, %v, want %v", page, err, tc.want)
			}
			for i, id := range tc.want {
				if page.Items[i].ID != id {
					t.Fatalf("candidates = %+v", page)
				}
			}
			ids := []string{"b", "c", "c", "d", "e", "unknown"}
			wantNames := map[string]string{}
			for _, id := range ids {
				u, err := directory.ValidateTaskAssignee(ctx, id)
				if slices.Contains(tc.want, id) {
					if err != nil || u.ID != id || u.Name == "" {
						t.Fatalf("candidate %q = %+v, %v", id, u, err)
					}
					wantNames[id] = u.Name
				} else if err == nil {
					t.Fatalf("unexpected candidate %q", id)
				}
			}
			names, err := directory.ResolveTaskAssigneeNames(ctx, ids)
			if err != nil || !maps.Equal(names, wantNames) {
				t.Fatalf("names = %v, %v, want %v", names, err, wantNames)
			}
			if tc.scope == "" && projection.lists != 0 {
				t.Fatal("self-only request read the tenant directory")
			}
		})
	}
}

func TestProjectTaskAssigneeRechecksSelectionAndNames(t *testing.T) {
	actor := assigneeActor("coordinator", identitysdk.DataScopeOrg)
	directory, users := assigneeDirectory(t, &actor)
	first, err := directory.ListTaskAssignees(t.Context(), runtimeengine.TaskAssigneeQuery{Limit: 1})
	if err != nil || first.Total != 2 || first.NextCursor != "a" {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	second, err := directory.ListTaskAssignees(t.Context(), runtimeengine.TaskAssigneeQuery{Cursor: first.NextCursor, Limit: 1})
	if err != nil || second.Total != 2 || len(second.Items) != 1 || second.Items[0].ID != "b" || second.NextCursor != "" {
		t.Fatalf("next page = %+v, %v", second, err)
	}
	users.users[1].OrgID = "west"
	if _, err := directory.ValidateTaskAssignee(t.Context(), "b"); runtimeengine.ErrorCode(err) != "backend.task.assignee_out_of_scope" {
		t.Fatalf("reassigned user = %v", err)
	}
	if names, err := directory.ResolveTaskAssigneeNames(t.Context(), []string{"b"}); err != nil || len(names) != 0 {
		t.Fatalf("reassigned user was still visible = %v, %v", names, err)
	}
	users.users[1].OrgID = "east"
	actor = assigneeActor("coordinator", "")
	if _, err := directory.ValidateTaskAssignee(t.Context(), "b"); runtimeengine.ErrorCode(err) != "backend.task.assignee_out_of_scope" {
		t.Fatalf("revoked grant = %v", err)
	}
}

func TestProjectTaskAssigneeUsesExplicitReportingAndDenial(t *testing.T) {
	actor := assigneeActor("dispatcher", identitysdk.DataScopeOrg)
	directory, _ := assigneeDirectory(t, &actor)
	// A reporting relationship becomes a scope only when granted.
	actor.AccessBundle.DataPolicies = append(actor.AccessBundle.DataPolicies, identitysdk.DataPolicy{
		Key: "reports", Resource: "identity.users", Action: "list", Effect: identitysdk.EffectAllow,
		Predicate: identitysdk.Predicate{Fact: "owner_user_id", Operator: identitysdk.OperatorIn, Value: "$subject.reporting_scope_user_ids"},
	}, identitysdk.DataPolicy{
		Key: "exclude", Resource: "identity.users", Action: "list", Effect: identitysdk.EffectDeny,
		Predicate: identitysdk.Predicate{Fact: "owner_user_id", Operator: identitysdk.OperatorEqual, Value: "b"},
	})
	got, err := directory.ResolveTaskAssigneeNames(t.Context(), []string{"b", "c"})
	if err != nil || !maps.Equal(got, map[string]string{"c": "Carol"}) {
		t.Fatalf("reported users = %v, %v", got, err)
	}
}

func TestProjectTaskAssigneeObeysFieldVisibility(t *testing.T) {
	actor := assigneeActor("coordinator", identitysdk.DataScopeOrg)
	directory, _ := assigneeDirectory(t, &actor)
	check := func(search string, want int) {
		t.Helper()
		page, err := directory.ListTaskAssignees(t.Context(), runtimeengine.TaskAssigneeQuery{Search: search})
		if err != nil || page.Total != want {
			t.Fatalf("search %q: %+v, %v", search, page, err)
		}
	}
	check("private@", 1)
	actor.AccessBundle.FieldPolicies = append(actor.AccessBundle.FieldPolicies, identitysdk.FieldPolicy{
		Resource: "identity.users", Field: "email", Read: true, Masked: true,
	})
	check("private@", 0)
	check("Bo", 1)
	actor.AccessBundle.FieldPolicies = append(actor.AccessBundle.FieldPolicies, identitysdk.FieldPolicy{
		Resource: "identity.users", Field: "name", Read: false,
	})
	check("Bo", 0)
	if names, err := directory.ResolveTaskAssigneeNames(t.Context(), []string{"b"}); err != nil || len(names) != 0 {
		t.Fatalf("hidden field returned via name lookup: %v, %v", names, err)
	}
}

func TestProjectTaskAssigneeRejectsInvalidAuthority(t *testing.T) {
	for _, mutate := range []func(*identitysdk.AccessBundle){
		func(b *identitysdk.AccessBundle) { b.Subject.TenantID = "other" },
		func(b *identitysdk.AccessBundle) { b.Subject.SubjectID = "c" },
		func(b *identitysdk.AccessBundle) { b.ExpiresAt = time.Now().Add(-time.Minute) },
		func(b *identitysdk.AccessBundle) { b.AuthorizationRevision = "other" },
	} {
		actor := assigneeActor("tenant_admin", identitysdk.DataScopeAll)
		mutate(actor.AccessBundle)
		directory, projection := assigneeDirectory(t, &actor)
		if page, err := directory.ListTaskAssignees(t.Context(), runtimeengine.TaskAssigneeQuery{}); err == nil || len(page.Items) != 0 || projection.lists != 0 {
			t.Fatalf("invalid authority read directory = %+v, %v", page, err)
		}
	}
}
