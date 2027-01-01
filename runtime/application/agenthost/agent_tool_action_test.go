package agenthost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

type gatewayActionProbe struct {
	err error
}

func (p *gatewayActionProbe) RequiresAgentProposal(context.Context, string, principalmodel.Principal) (bool, string, error) {
	return false, "low", nil
}

func (p *gatewayActionProbe) InvokeAgentAction(context.Context, AgentToolActionInvocation) (AgentToolActionInvocationResult, error) {
	// Simulate a port that stages a result before discovering a commit error.
	return AgentToolActionInvocationResult{Record: "customer-1"}, p.err
}

func TestAgentToolActionCommitFailure(t *testing.T) {
	auth, initiator, schema, _ := agentAuthorizationFixture()
	tools := []string{AgentToolInvokeAction}
	schema.full.Skills[0].AllowedTools = tools
	credentials := NewAgentTaskCredentialApplicationService([]byte(strings.Repeat("k", 32)), nil, nil)
	token, err := credentials.Issue(t.Context(), AgentTaskCredentialClaims{
		TenantID: initiator.TenantID, ProcessID: "review", TaskRunID: "step", AllowedTools: tools,
		Principal: agentsdk.PrincipalReference{UserID: initiator.UserID, RoleKey: initiator.RoleKey, TenantID: initiator.TenantID},
	}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	probe := &gatewayActionProbe{}
	g := NewAgentToolGateway(AgentToolGatewayDependencies{Authorization: auth, Credentials: credentials, Actions: probe, Risk: probe})
	req := AgentToolInvocationRequest{
		Credential: token, TenantID: initiator.TenantID, ProcessID: "review", TaskRunID: "step", Initiator: initiator,
		Identity: agentsdk.AgentTaskIdentity{Mode: agentsdk.AgentTaskIdentityInherit}, TaskKey: "customer.review", TaskVersion: "1.0.0",
		Tool: AgentToolInvokeAction, IdempotencyKey: "revise", Input: map[string]any{"object_key": "customer", "action_key": "customer.update", "record_id": "customer-1"},
	}
	probe.err = apperror.New(apperror.KindConflict, recordmodel.RelatedConflictCode, nil, nil)
	got, err := g.Invoke(t.Context(), req)
	if !errors.Is(err, probe.err) || got.Status != "failed" || got.Output != nil || got.TrustClass != "" || got.Tool != AgentToolInvokeAction {
		t.Fatalf("unexpected failed invocation: %+v %v", got, err)
	}
	probe.err = context.DeadlineExceeded
	req.IdempotencyKey = "timeout"
	got, err = g.Invoke(t.Context(), req)
	if apperror.CodeOf(err) != "agent.tool.timeout" || got.Status != "failed" || got.Output != nil || got.TrustClass != "" {
		t.Fatalf("unexpected timeout: %+v %v", got, err)
	}
	probe.err = nil
	req.IdempotencyKey = "committed"
	got, err = g.Invoke(t.Context(), req)
	out, ok := got.Output.(AgentToolActionInvocationResult)
	if err != nil || !ok || out.Record != "customer-1" || got.Status != "executed" || got.TrustClass != "effect_result" {
		t.Fatalf("missing committed result: %+v %v", got, err)
	}
}
