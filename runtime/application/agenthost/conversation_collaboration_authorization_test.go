package agenthost

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	agent "github.com/domainry/domainry-agent-sdk"
	identity "github.com/domainry/domainry-identity-sdk"
	principal "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	fixture "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

type collaborationPrincipalError struct{ err error }

func (r collaborationPrincipalError) Resolve(context.Context, identity.PrincipalResolutionRequest) (identity.PrincipalResolution, error) {
	return identity.PrincipalResolution{}, r.err
}

func TestConversationCollaborationIdentityDenialsRemainDenials(t *testing.T) {
	h, _, _, a := newConversationBusinessFixture(t)
	request := agent.ConversationCollaborationAuthorizationRequest{Authority: a, OwnerUserID: a.UserID, Operations: []string{"view"}}
	for _, class := range []identity.ErrorClass{identity.ErrorClassForbidden, identity.ErrorClassNotFound} {
		h.principals = collaborationPrincipalError{&identity.Error{Class: class, Code: "identity.subject_not_found"}}
		decision, err := h.AuthorizeConversationCollaboration(t.Context(), request)
		if err != nil || len(decision.Allowed) != 0 {
			t.Fatal("Identity denial became unavailable", class, decision, err)
		}
		var coded *agent.Error
		if _, err := h.principal(t.Context(), a); !errors.As(err, &coded) || coded.Class != "forbidden" {
			t.Fatal("role/subject denial misclassified", class, err)
		}
	}
	h.principals = collaborationPrincipalError{&identity.Error{Class: identity.ErrorClassUnavailable, Code: "identity.temporarily_unavailable"}}
	if _, err := h.AuthorizeConversationCollaboration(t.Context(), request); err == nil {
		t.Fatal("unavailable Identity treated as a policy decision")
	}
}

func TestConversationCollaborationUsesCurrentRoleAndActualDelegationOwner(t *testing.T) {
	h, resolver, records, a := newConversationBusinessFixture(t)
	grant := func(viewScope identity.DataScope) {
		resolver.mu.Lock()
		defer resolver.mu.Unlock()
		resolver.principal = fixture.Attach(principal.Principal{Principal: identity.Principal{Known: true, TenantID: a.TenantID, UserID: a.UserID, RoleKey: a.RoleKey}}, fixture.Bundle{Key: a.RoleKey, Permissions: []string{
			agent.ConversationCollaborationPermission("view").Key,
			agent.ConversationCollaborationPermission("execution_read").Key,
			agent.ConversationToolActionPrefix + "agent_delegate",
		}, DataPolicies: []fixture.DataPolicyFixture{
			{ObjectKey: "agent.collaboration", Action: "view", Scope: viewScope, Read: true},
			{ObjectKey: "agent.collaboration", Action: "execution_read", Scope: identity.DataScopeAll, Read: true},
			{ObjectKey: "agent.conversation_tools", Action: "agent_delegate", Scope: identity.DataScopeAll, Read: true},
		}})
	}
	grant(identity.DataScopeOwner)
	request := agent.ConversationCollaborationAuthorizationRequest{Authority: a, OwnerUserID: "other-owner", DelegationID: "delegation-1", FromAgentID: "from", ToAgentID: "to", Operations: []string{"view", "execution_read", "manage", "unknown"}}
	decision, err := h.AuthorizeConversationCollaboration(t.Context(), request)
	if err != nil || !slices.Equal(decision.Allowed, []string{"execution_read"}) {
		t.Fatal("foreign owner ignored", decision, err)
	}
	if resolver.request.SubjectID != identity.SubjectID(a.UserID) || resolver.request.RoleKey != a.RoleKey || resolver.tenant != a.TenantID {
		t.Fatal("role or tenant not resolved", resolver.request, resolver.tenant)
	}
	request.OwnerUserID = a.UserID
	decision, err = h.AuthorizeConversationCollaboration(t.Context(), request)
	if err != nil || !slices.Equal(decision.Allowed, []string{"view", "execution_read"}) {
		t.Fatal("owner policy rejected own delegation", decision, err)
	}
	grant(identity.DataScopeAll)
	request.OwnerUserID = "other-owner"
	decision, err = h.AuthorizeConversationCollaboration(t.Context(), request)
	if err != nil || !slices.Contains(decision.Allowed, "view") {
		t.Fatal("current policy edit not observed", decision, err)
	}
	var definition agent.ConversationToolDefinition
	for _, d := range agent.ConversationCollaborationTools() {
		if d.Key == "agent_delegate" {
			definition = d
		}
	}
	authorization, err := h.AuthorizeConversationTool(t.Context(), agent.ConversationToolRequest{Authority: a, Definition: definition})
	if err != nil || !authorization.Granted {
		t.Fatal("registered collaboration tool not authorized", authorization, err)
	}
	definition.Version = "unregistered-version"
	if authorization, err := h.AuthorizeConversationTool(t.Context(), agent.ConversationToolRequest{Authority: a, Definition: definition}); err != nil || authorization.Granted {
		t.Fatal("unregistered tool version authorized", authorization, err)
	}
	if err := h.ValidateConversationAgentSubjects(t.Context(), a, []string{a.UserID}); err != nil {
		t.Fatal("actual subject rejected", err)
	}
	if err := h.ValidateConversationAgentSubjects(t.Context(), a, []string{"unrelated-user"}); err == nil {
		t.Fatal("mismatched resolved user accepted")
	}
	foreign := request
	foreign.Authority.TenantID = "foreign"
	before := resolver.checks
	if decision, err := h.AuthorizeConversationCollaboration(t.Context(), foreign); err != nil || len(decision.Allowed) != 0 || resolver.checks != before {
		t.Fatal("foreign tenant reached Identity")
	}
	resolver.revoke()
	if decision, err := h.AuthorizeConversationCollaboration(t.Context(), request); err != nil || len(decision.Allowed) != 0 {
		t.Fatal("revoked role still authorized")
	}
	if err := h.ValidateConversationAgentSubjects(t.Context(), a, []string{a.UserID}); err == nil {
		t.Fatal("inactive subject allowed shared use")
	}
	if records.queries != 0 {
		t.Fatal("collaboration policy read business records")
	}
}

func TestConversationCollaborationBatchResolvesPrincipalOnce(t *testing.T) {
	h, resolver, _, a := newConversationBusinessFixture(t)
	resolver.mu.Lock()
	resolver.principal = fixture.Attach(principal.Principal{Principal: identity.Principal{Known: true, TenantID: a.TenantID, UserID: a.UserID, RoleKey: a.RoleKey}}, fixture.Bundle{
		Key: a.RoleKey,
		Permissions: []string{
			agent.ConversationCollaborationPermission("view").Key,
			agent.ConversationCollaborationPermission("execution_read").Key,
		},
		DataPolicies: []fixture.DataPolicyFixture{
			{ObjectKey: "agent.collaboration", Action: "view", Scope: identity.DataScopeAll, Read: true},
			{ObjectKey: "agent.collaboration", Action: "execution_read", Scope: identity.DataScopeAll, Read: true},
		},
	})
	resolver.mu.Unlock()
	requests := make([]agent.ConversationCollaborationAuthorizationRequest, 10)
	for index := range requests {
		requests[index] = agent.ConversationCollaborationAuthorizationRequest{
			Authority: a, OwnerUserID: fmt.Sprintf("owner-%02d", index), DelegationID: fmt.Sprintf("delegation-%02d", index),
			Operations: []string{"view", "execution_read"},
		}
	}
	before := resolver.checks
	decisions, itemErrors, err := h.AuthorizeConversationCollaborations(t.Context(), requests)
	if err != nil {
		t.Fatal(err)
	}
	if resolver.checks-before != 1 {
		t.Fatalf("principal resolutions=%d want 1", resolver.checks-before)
	}
	if len(decisions) != len(requests) || len(itemErrors) != len(requests) {
		t.Fatalf("authorization lengths=%d/%d want %d", len(decisions), len(itemErrors), len(requests))
	}
	for index, decision := range decisions {
		if itemErrors[index] != nil || !slices.Equal(decision.Allowed, requests[index].Operations) || decision.Revision == "" {
			t.Fatalf("decision %d=%+v item_error=%v", index, decision, itemErrors[index])
		}
	}
}

func TestConversationCollaborationBatchRejectsMixedAuthorityAndOversizeBeforePrincipalResolution(t *testing.T) {
	h, resolver, _, a := newConversationBusinessFixture(t)
	request := agent.ConversationCollaborationAuthorizationRequest{Authority: a, OwnerUserID: a.UserID, Operations: []string{"view"}}
	other := request
	other.Authority.UserID = "other"
	before := resolver.checks
	if _, _, err := h.AuthorizeConversationCollaborations(t.Context(), []agent.ConversationCollaborationAuthorizationRequest{request, other}); err == nil {
		t.Fatal("mixed authority batch was accepted")
	}
	if resolver.checks != before {
		t.Fatalf("mixed authority resolved principal %d times", resolver.checks-before)
	}
	requests := make([]agent.ConversationCollaborationAuthorizationRequest, conversationCollaborationAuthorizationBatchLimit+1)
	for index := range requests {
		requests[index] = request
	}
	if _, _, err := h.AuthorizeConversationCollaborations(t.Context(), requests); err == nil {
		t.Fatal("oversize collaboration batch was accepted")
	}
	if resolver.checks != before {
		t.Fatalf("oversize batch resolved principal %d times", resolver.checks-before)
	}
}
