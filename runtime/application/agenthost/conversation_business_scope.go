package agenthost

import agentsdk "github.com/domainry/domainry-agent-sdk"

// cursorScope is also the evidence scope binding. Record continuations are now
// owned by QueryPage and no longer encoded by the Agent host.
func (h *ConversationBusinessHost) cursorScope(a agentsdk.ConversationAuthority) string {
	return conversationBusinessDigest([]string{h.source, a.RuntimeID, a.TenantID, a.UserID})
}
