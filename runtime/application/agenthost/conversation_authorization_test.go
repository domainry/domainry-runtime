package agenthost

import (
	"testing"

	agentsdk "github.com/domainry/domainry-agent-sdk"
)

func TestConversationExecutionAuthorizationUsesCurrentRuntimePrincipal(t *testing.T) {
	host, resolver, _, a := newConversationBusinessFixture(t)
	in := agentsdk.ConversationExecutionAuthorizationRequest{Authority: a, ConversationID: "conversation", RunID: "run", Stage: "execute"}
	if authorization, err := host.AuthorizeConversationExecution(t.Context(), in); err != nil || !authorization.Granted || authorization.Revision == "" {
		t.Fatalf("current authenticated owner authorization=%+v err=%v", authorization, err)
	}
	if resolver.request.SubjectID != "operator" || resolver.request.RoleKey != a.RoleKey || resolver.tenant != string(host.application.TenantID) {
		t.Fatal("current principal not resolved in host application")
	}
	for _, change := range []string{"runtime", "tenant", "user", "known"} {
		forged := in
		switch change {
		case "runtime":
			forged.Authority.RuntimeID = "another-runtime"
		case "tenant":
			forged.Authority.TenantID = "another-tenant"
		case "user":
			forged.Authority.UserID = "another-user"
		case "known":
			forged.Authority.Known = false
		}
		if authorization, _ := host.AuthorizeConversationExecution(t.Context(), forged); authorization.Granted {
			t.Fatalf("forged %s accepted", change)
		}
	}
	resolver.revoke()
	if authorization, _ := host.AuthorizeConversationExecution(t.Context(), in); authorization.Granted {
		t.Fatal("queued identity snapshot survived current principal revocation")
	}
}
