package agenthost

import (
	"context"
	"errors"
	"fmt"
	"time"

	agent "github.com/domainry/domainry-agent-sdk"
	identity "github.com/domainry/domainry-identity-sdk"
	"github.com/domainry/domainry-identity-sdk/authorization/evaluator"
	principal "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

const conversationCollaborationAuthorizationBatchLimit = 256

// Agent loads delegation facts and intersects this current Identity decision
// with the delegation's participant/executor grant. Runtime supplies policy,
// never a second delegation store or a client-selected acting Agent identity.
func (h *ConversationBusinessHost) AuthorizeConversationCollaboration(ctx context.Context, in agent.ConversationCollaborationAuthorizationRequest) (agent.ConversationCollaborationAuthorization, error) {
	decisions, itemErrors, err := h.AuthorizeConversationCollaborations(ctx, []agent.ConversationCollaborationAuthorizationRequest{in})
	if err != nil {
		return agent.ConversationCollaborationAuthorization{}, err
	}
	if itemErrors[0] != nil {
		return agent.ConversationCollaborationAuthorization{}, itemErrors[0]
	}
	return decisions[0], nil
}

// AuthorizeConversationCollaborations is the real resource collection
// boundary. Every request must share one authority, so Runtime resolves the
// current Identity principal once and evaluates all resource facts at one
// authorization timestamp. Item failures retain input order; this method never
// emulates batching by calling AuthorizeConversationCollaboration in a loop.
func (h *ConversationBusinessHost) AuthorizeConversationCollaborations(ctx context.Context, requests []agent.ConversationCollaborationAuthorizationRequest) ([]agent.ConversationCollaborationAuthorization, []error, error) {
	decisions := make([]agent.ConversationCollaborationAuthorization, len(requests))
	itemErrors := make([]error, len(requests))
	if len(requests) == 0 {
		return decisions, itemErrors, nil
	}
	if len(requests) > conversationCollaborationAuthorizationBatchLimit {
		return nil, nil, fmt.Errorf("Conversation collaboration authorization batch size %d exceeds limit %d: %w", len(requests), conversationCollaborationAuthorizationBatchLimit, conversationBusinessError("bad_request"))
	}
	authority := requests[0].Authority
	for index := 1; index < len(requests); index++ {
		if requests[index].Authority != authority {
			return nil, nil, fmt.Errorf("Conversation collaboration authorization batch mixes authority at index %d: %w", index, conversationBusinessError("bad_request"))
		}
	}
	p, err := h.principal(ctx, authority)
	if err != nil {
		var denied *agent.Error
		if errors.As(err, &denied) && (denied.Class == "forbidden" || denied.Class == "not_found") {
			return decisions, itemErrors, nil
		}
		return nil, nil, fmt.Errorf("resolve Conversation collaboration authorization batch principal: %w", err)
	}
	now := time.Now().UTC()
	for index, request := range requests {
		decisions[index], err = authorizeConversationCollaborationForPrincipal(request, p, now)
		if err != nil {
			itemErrors[index] = fmt.Errorf("authorize Conversation collaboration batch item %d: %w", index, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("authorize Conversation collaboration batch: %w", err)
	}
	return decisions, itemErrors, nil
}

func authorizeConversationCollaborationForPrincipal(in agent.ConversationCollaborationAuthorizationRequest, p principal.Principal, now time.Time) (agent.ConversationCollaborationAuthorization, error) {
	var out agent.ConversationCollaborationAuthorization
	if in.OwnerUserID == "" {
		return out, nil
	}
	out.Revision = string(p.AccessBundle.AuthorizationRevision)
	for _, operation := range in.Operations {
		permission := agent.ConversationCollaborationPermission(operation)
		if permission == nil {
			continue
		}
		decision, err := evaluator.Evaluate(*p.AccessBundle, identity.AccessRequest{ObjectKey: permission.ResourceKey, Action: permission.OperationKey}, identity.ResourceFacts{"owner_user_id": in.OwnerUserID, "tenant_id": in.Authority.TenantID, "delegation_id": in.DelegationID, "from_agent_id": in.FromAgentID, "to_agent_id": in.ToAgentID}, now)
		if err != nil {
			return agent.ConversationCollaborationAuthorization{}, conversationBusinessReadError(err)
		}
		if decision.Allowed {
			out.Allowed = append(out.Allowed, operation)
		}
	}
	return out, nil
}

func (h *ConversationBusinessHost) ValidateConversationAgentSubjects(ctx context.Context, a agent.ConversationAuthority, users []string) error {
	if len(users) > 64 {
		return &agent.Error{Class: "bad_request", Code: "agent.conversation.agent_sharing_invalid"}
	}
	if _, err := h.principal(ctx, a); err != nil {
		return err
	}
	for _, user := range users {
		// Membership resolution is not an operation authorization and its
		// principal is never passed to the actual reader's tool/data calls.
		subject := agent.ConversationAuthority{Known: true, RuntimeID: a.RuntimeID, TenantID: a.TenantID, UserID: user}
		if _, err := h.principal(ctx, subject); err != nil {
			return err
		}
	}
	return ctx.Err()
}

var _ agent.ConversationCollaborationAuthorizer = (*ConversationBusinessHost)(nil)
var _ agent.ConversationAgentSubjectValidator = (*ConversationBusinessHost)(nil)
