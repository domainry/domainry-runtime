package agenthost

import (
	"context"
	"errors"
	"slices"
	"testing"

	agent "github.com/domainry/domainry-agent-sdk"
)

type savedToolResults struct {
	checks []string
	denied error
}

func (r *savedToolResults) AuthorizeConversationToolResult(_ context.Context, request agent.ConversationToolRequest, result agent.ConversationToolResult) error {
	r.checks = append(r.checks, request.Call.ID)
	if result.ResourceID == "revoked" {
		return r.denied
	}
	return nil
}

func TestConversationSourcePolicy(t *testing.T) {
	host, resolver, _, authority := newConversationBusinessFixture(t)
	tool := agent.ConversationToolDefinition{Key: "crm_search_accounts", ActionKey: agent.ConversationToolActionPrefix + "crm_search_accounts", Version: "1", Effect: "read", Idempotency: "natural"}
	reader := &savedToolResults{denied: errors.New("record access revoked")}
	policy := host.NewConversationSourcePolicy([]agent.ConversationToolDefinition{tool}, reader)
	ids := []string{"denied", "allowed", "wrong-version", "wrong-call", "unfinished", "unselected"}
	requests := make([]agent.ConversationToolRequest, len(ids))
	results := make([]agent.ConversationToolResult, len(ids))
	for i, id := range ids {
		requests[i].Authority = authority
		requests[i].Definition = tool
		requests[i].Call.Name = tool.Key
		requests[i].Call.ID = id
		results[i].Status = "completed"
	}
	results[0].ResourceID = "revoked"
	requests[2].Definition.Version = "2"
	requests[3].Call.Name = "wrong_tool"
	results[4].Status = "pending"
	requests[5].Definition = agent.BusinessConversationTools()[0]
	requests[5].Call.Name = requests[5].Definition.Key
	before := resolver.checks
	echoed, available, grants, itemErrors, err := policy.AuthorizeConversationSourceRecords(t.Context(), ids, requests, results)
	if err != nil || !slices.Equal(ids, echoed) || !slices.Equal(available, []bool{true, true, false, false, false, false}) || len(grants) != len(ids) || len(itemErrors) != len(ids) {
		t.Fatalf("batch alignment: %v %v %v", echoed, available, err)
	}
	if resolver.checks-before != 1 || !slices.Equal(reader.checks, ids[:2]) {
		t.Fatalf("identity lookups=%d result checks=%v", resolver.checks-before, reader.checks)
	}
	for i, grant := range grants {
		if grant.Granted != (i == 1) || (i == 0 && !errors.Is(itemErrors[i], reader.denied)) || (i != 0 && itemErrors[i] != nil) {
			t.Fatalf("decision %q: %+v %v", ids[i], grant, itemErrors[i])
		}
	}
	resolver.revoke()
	if _, _, _, _, err := policy.AuthorizeConversationSourceRecords(t.Context(), ids, requests, results); err == nil || len(reader.checks) != 2 {
		t.Fatalf("stale principal reused: %v", err)
	}
}

func TestConversationSourcePolicyRejectsInvalidBatches(t *testing.T) {
	host, resolver, _, authority := newConversationBusinessFixture(t)
	reader := &savedToolResults{}
	policy := host.NewConversationSourcePolicy(nil, reader)
	request := agent.ConversationToolRequest{Authority: authority}
	other := request
	other.Authority.TenantID = "other"
	before := resolver.checks
	for _, tc := range []struct {
		name     string
		policy   *ConversationSourcePolicy
		ids      []string
		requests []agent.ConversationToolRequest
	}{
		{"unbound", nil, []string{"a"}, []agent.ConversationToolRequest{request}},
		{"no_reader", host.NewConversationSourcePolicy(nil, nil), []string{"a"}, []agent.ConversationToolRequest{request}},
		{"mismatch", policy, []string{"a"}, nil},
		{"empty", policy, []string{""}, []agent.ConversationToolRequest{request}},
		{"duplicate", policy, []string{"a", "a"}, []agent.ConversationToolRequest{request, request}},
		{"mixed_tenant", policy, []string{"a", "b"}, []agent.ConversationToolRequest{request, other}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ids, available, grants, items, err := tc.policy.AuthorizeConversationSourceRecords(t.Context(), tc.ids, tc.requests, make([]agent.ConversationToolResult, len(tc.ids)))
			if err == nil || ids != nil || available != nil || grants != nil || items != nil {
				t.Fatalf("invalid batch produced decisions: %v", err)
			}
		})
	}
	if resolver.checks != before || len(reader.checks) != 0 {
		t.Fatal("invalid batch reached an authority")
	}
}
