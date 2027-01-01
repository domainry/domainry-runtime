package agenthost

import (
	"context"
	"errors"
	"slices"

	agent "github.com/domainry/domainry-agent-sdk"
)

// ConversationSourcePolicy pairs the current application authority with
// the result reader of the exact product tools selected at host assembly.
type ConversationSourcePolicy struct {
	business *ConversationBusinessHost
	results  agent.ConversationToolResultAuthorizer
	selected conversationToolAuthorizationCatalog
}

func (h *ConversationBusinessHost) NewConversationSourcePolicy(definitions []agent.ConversationToolDefinition, results agent.ConversationToolResultAuthorizer) *ConversationSourcePolicy {
	return &ConversationSourcePolicy{business: h, results: results, selected: newToolAuthorizationCatalog(definitions)}
}

// AuthorizeConversationSourceRecords implements the Agent host's stored-result
// batch port. Assembly completes before the Agent service is published. A
// management-only binding has no result reader and cannot replay tool output.
func (policy *ConversationSourcePolicy) AuthorizeConversationSourceRecords(ctx context.Context, ids []string, requests []agent.ConversationToolRequest, results []agent.ConversationToolResult) ([]string, []bool, []agent.ConversationToolAuthorization, []error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	if len(ids) > conversationToolAuthorizationBatchLimit {
		return nil, nil, nil, nil, errors.New("conversation source batch exceeds limit")
	}
	if len(ids) != len(requests) || len(ids) != len(results) {
		return nil, nil, nil, nil, errors.New("conversation source batch lengths differ")
	}
	if len(ids) == 0 {
		return nil, nil, nil, nil, nil
	}
	if policy == nil || policy.business == nil || policy.results == nil {
		return nil, nil, nil, nil, errors.New("conversation source result authorization unavailable")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return nil, nil, nil, nil, errors.New("conversation source batch requires unique item IDs")
		}
		seen[id] = true
	}
	authorizations, itemErrors, err := policy.business.authorizeConversationToolCatalogBatch(ctx, requests, policy.selected)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	available := make([]bool, len(ids))
	for i, request := range requests {
		if err := ctx.Err(); err != nil {
			return nil, nil, nil, nil, err
		}
		key := request.Definition.Key
		available[i] = policy.selected.contains(request.Definition) && request.Call.Name == key && results[i].Status == "completed"
		if !available[i] || itemErrors[i] != nil || !authorizations[i].Granted {
			authorizations[i] = agent.ConversationToolAuthorization{}
			continue
		}
		// A current action grant alone cannot validate old rows, fields,
		// report evidence or the connected account behind a saved result.
		if err := policy.results.AuthorizeConversationToolResult(ctx, request, results[i]); err != nil {
			authorizations[i] = agent.ConversationToolAuthorization{}
			itemErrors[i] = err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	return slices.Clone(ids), available, authorizations, itemErrors, nil
}
