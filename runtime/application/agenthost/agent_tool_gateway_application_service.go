package agenthost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	agentmodel "github.com/domainry/domainry-agent-sdk/state"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/ratelimit"
	"github.com/domainry/domainry-foundation/telemetry"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

const (
	AgentToolQueryRecords = agentsdk.AgentToolQueryRecords
	AgentToolGetRecord    = agentsdk.AgentToolGetRecord
	AgentToolInvokeAction = agentsdk.AgentToolInvokeAction
)

type AgentToolQueryPort interface {
	QueryAgentRecords(context.Context, string, map[string]any, AgentToolFieldScope, principalmodel.Principal) (any, error)
	GetAgentRecord(context.Context, string, string, AgentToolFieldScope, principalmodel.Principal) (any, error)
}

type AgentToolFieldScope struct{ VisibleFields map[string][]string }

type AgentToolActionPort interface {
	InvokeAgentAction(context.Context, AgentToolActionInvocation) (AgentToolActionInvocationResult, error)
}

type AgentToolActionInvocation struct {
	ActionKey, ObjectKey, RecordID string
	Input                          map[string]any
	Principal                      principalmodel.Principal
	RequestID, IdempotencyKey      string
}

type AgentToolActionInvocationResult struct {
	Record any
	Object any
}

type AgentToolRiskPolicy interface {
	RequiresAgentProposal(context.Context, string, principalmodel.Principal) (bool, string, error)
}

type AgentToolGatewayDependencies struct {
	Authorization *AgentAuthorizationApplicationService
	Credentials   *AgentTaskCredentialApplicationService
	Queries       AgentToolQueryPort
	Actions       AgentToolActionPort
	Risk          AgentToolRiskPolicy
	Knowledge     AgentToolKnowledgePort
	RateLimiter   ratelimit.Limiter
}

type AgentToolGateway struct{ dependencies AgentToolGatewayDependencies }

func NewAgentToolGateway(dependencies AgentToolGatewayDependencies) *AgentToolGateway {
	return &AgentToolGateway{dependencies: dependencies}
}

type AgentToolInvocationRequest struct {
	Credential                                                  string
	TenantID, ProcessID, TaskRunID                              string
	Initiator                                                   principalmodel.Principal
	Identity                                                    agentsdk.AgentTaskIdentity
	ExpectedRotationVersion                                     int
	TaskKey, TaskVersion                                        string
	NodeAllowedObjects, NodeAllowedActions, NodeAllowedOutcomes []string
	Tool                                                        string
	Input                                                       map[string]any
	IdempotencyKey                                              string
}

type AgentToolInvocationResult struct {
	Knowledge     *agentmodel.AgentTaskKnowledgeEvidence `json:"-"`
	TrustClass    string                                 `json:"trust_class,omitempty"`
	Status        string                                 `json:"status"`
	Tool          string                                 `json:"tool"`
	Output        any                                    `json:"output,omitempty"`
	Proposal      any                                    `json:"proposal,omitempty"`
	Authorization agentmodel.AgentAuthorizationEvidence  `json:"authorization"`
}

func (g *AgentToolGateway) Invoke(ctx context.Context, request AgentToolInvocationRequest) (result AgentToolInvocationResult, err error) {
	ctx, span := telemetry.StartUseCase(ctx, "agent.tool.invoke", attribute.String("tenant.id", request.TenantID), attribute.String("workflow.process_id", request.ProcessID), attribute.String("agent.task_run_id", request.TaskRunID), attribute.String("agent.tool", request.Tool))
	defer func() { telemetry.EndUseCase(span, err, result.Status) }()
	if g == nil || g.dependencies.Authorization == nil || g.dependencies.Credentials == nil {
		return result, apperror.New(apperror.KindUnavailable, "agent.tool.gateway_unavailable", nil, nil)
	}
	request.Tool = strings.TrimSpace(request.Tool)
	if _, supported := agentsdk.LookupAgentTool(request.Tool); !supported {
		return result, apperror.New(apperror.KindForbidden, "agent.tool.not_allowed", nil, nil)
	}
	claims, err := g.dependencies.Credentials.Verify(ctx, request.Credential, AgentTaskCredentialScope{TenantID: request.TenantID, ProcessID: request.ProcessID, TaskRunID: request.TaskRunID, Tool: request.Tool})
	if err != nil {
		return result, err
	}
	authorization, err := g.dependencies.Authorization.AuthorizeTask(ctx, AgentTaskAuthorizationRequest{Initiator: request.Initiator, Identity: request.Identity, ExpectedRotationVersion: request.ExpectedRotationVersion, TaskKey: request.TaskKey, TaskVersion: request.TaskVersion, NodeAllowedObjects: request.NodeAllowedObjects, NodeAllowedActions: request.NodeAllowedActions, NodeAllowedOutcomes: request.NodeAllowedOutcomes})
	if err != nil {
		return result, err
	}
	if claims.Principal.UserID != authorization.Principal.UserID || claims.Principal.RoleKey != authorization.Principal.RoleKey {
		return result, apperror.New(apperror.KindForbidden, "agent.credential.principal_denied", nil, nil)
	}
	if !agentContains(authorization.AllowedTools, request.Tool) {
		return result, apperror.New(apperror.KindForbidden, "agent.tool.not_allowed", nil, nil)
	}
	input, err := json.Marshal(request.Input)
	maxInput := authorization.Task.ExecutionLimits.MaxInputBytes
	if maxInput <= 0 {
		maxInput = 64 * 1024
	}
	if err != nil || len(input) > maxInput {
		return result, apperror.New(apperror.KindBadRequest, "agent.tool.input_invalid", err, nil)
	}
	if g.dependencies.RateLimiter != nil {
		decision, rateErr := g.dependencies.RateLimiter.Allow(ctx, "agent_tool:"+request.TenantID+":"+request.TaskRunID, maxAgentToolCalls(authorization.Task), time.Minute)
		if rateErr != nil {
			return result, rateErr
		}
		if !decision.Allowed {
			return result, apperror.New(apperror.KindRateLimited, "agent.tool.rate_limited", nil, nil)
		}
	}
	result = AgentToolInvocationResult{Tool: request.Tool, Authorization: authorization.Evidence}
	timeout := time.Duration(authorization.Task.ExecutionLimits.TimeoutSeconds) * time.Second
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	switch request.Tool {
	case agentsdk.AgentToolKnowledgeSearch, agentsdk.AgentToolKnowledgeRead:
		if g.dependencies.Knowledge == nil {
			return result, apperror.New(apperror.KindUnavailable, "agent.tool.knowledge_unavailable", nil, nil)
		}
		libraryID, value, inputErr := agentKnowledgeToolInput(request.Tool, request.Input)
		if inputErr != nil {
			return result, inputErr
		}
		var knowledge AgentToolKnowledgeResult
		if request.Tool == agentsdk.AgentToolKnowledgeSearch {
			knowledge, err = g.dependencies.Knowledge.SearchAgentKnowledge(ctx, libraryID, value, authorization.Principal)
		} else {
			knowledge, err = g.dependencies.Knowledge.ReadAgentKnowledge(ctx, libraryID, value, authorization.Principal)
		}
		if err == nil {
			operation := "search"
			if request.Tool == agentsdk.AgentToolKnowledgeRead {
				operation = "fetch"
			}
			if knowledge.Knowledge == nil || knowledge.Knowledge.Validate() != nil || knowledge.Knowledge.LibraryID != libraryID || knowledge.Knowledge.Operation != operation {
				return result, apperror.New(apperror.KindUnavailable, "agent.tool.knowledge_result_invalid", nil, nil)
			}
			if operation == "fetch" {
				for _, c := range knowledge.Knowledge.Citations {
					if c.DocumentID != value {
						return result, apperror.New(apperror.KindUnavailable, "agent.tool.knowledge_result_invalid", nil, nil)
					}
				}
			}
			result.Output, result.Knowledge = knowledge.Output, knowledge.Knowledge.Clone()
			result.TrustClass = "external_data"
		}
		result.Status = "executed"
	case AgentToolQueryRecords:
		if g.dependencies.Queries == nil {
			return result, apperror.New(apperror.KindUnavailable, "agent.tool.query_unavailable", nil, nil)
		}
		objectKey := agentToolString(request.Input, "object_key")
		if !agentContains(authorization.AllowedObjects, objectKey) {
			return result, apperror.New(apperror.KindForbidden, "agent.tool.object_denied", nil, nil)
		}
		result.Output, err = g.dependencies.Queries.QueryAgentRecords(ctx, objectKey, agentToolMap(request.Input["query"]), AgentToolFieldScope{VisibleFields: authorization.VisibleFields}, authorization.Principal)
		result.TrustClass = "authorized_runtime_data"
		result.Status = "executed"
	case AgentToolGetRecord:
		if g.dependencies.Queries == nil {
			return result, apperror.New(apperror.KindUnavailable, "agent.tool.query_unavailable", nil, nil)
		}
		objectKey, recordID := agentToolString(request.Input, "object_key"), agentToolString(request.Input, "record_id")
		if !agentContains(authorization.AllowedObjects, objectKey) || recordID == "" {
			return result, apperror.New(apperror.KindForbidden, "agent.tool.record_denied", nil, nil)
		}
		result.Output, err = g.dependencies.Queries.GetAgentRecord(ctx, objectKey, recordID, AgentToolFieldScope{VisibleFields: authorization.VisibleFields}, authorization.Principal)
		result.TrustClass = "authorized_runtime_data"
		result.Status = "executed"
	case AgentToolInvokeAction:
		actionKey, objectKey, recordID := agentToolString(request.Input, "action_key"), agentToolString(request.Input, "object_key"), agentToolString(request.Input, "record_id")
		if !agentContains(authorization.AllowedActions, actionKey) || !agentContains(authorization.AllowedObjects, objectKey) {
			return result, apperror.New(apperror.KindForbidden, "agent.tool.action_denied", nil, nil)
		}
		if authorization.Task.SideEffectMode == agentsdk.AgentTaskSideEffectAnalysisOnly {
			return result, apperror.New(apperror.KindForbidden, "agent.tool.write_denied", nil, nil)
		}
		if strings.TrimSpace(request.IdempotencyKey) == "" {
			return result, apperror.New(apperror.KindBadRequest, "agent.tool.idempotency_required", nil, nil)
		}
		if g.dependencies.Risk == nil {
			return result, apperror.New(apperror.KindUnavailable, "agent.tool.risk_policy_unavailable", nil, nil)
		}
		requiresProposal, _, riskErr := g.dependencies.Risk.RequiresAgentProposal(ctx, actionKey, authorization.Principal)
		if riskErr != nil {
			return result, riskErr
		}
		data := agentToolMap(request.Input["data"])
		if authorization.Task.SideEffectMode == agentsdk.AgentTaskSideEffectProposalOnly || requiresProposal {
			result.Proposal = agentProposalDraft(actionKey, objectKey, recordID, data, "agent_task", request.TaskRunID, map[string]any{
				"process_id": request.ProcessID, "task_run_id": request.TaskRunID,
				"idempotency_key": request.IdempotencyKey, "execution_mode": authorization.Identity.Mode,
				"service_principal_key": authorization.Identity.ServicePrincipalKey,
			})
			result.Status = "proposal_required"
		} else {
			if g.dependencies.Actions == nil {
				return result, apperror.New(apperror.KindUnavailable, "agent.tool.action_unavailable", nil, nil)
			}
			var actionResult AgentToolActionInvocationResult
			actionResult, err = g.dependencies.Actions.InvokeAgentAction(ctx, AgentToolActionInvocation{ActionKey: actionKey, ObjectKey: objectKey, RecordID: recordID, Input: data, Principal: authorization.Principal, RequestID: authorization.Principal.RequestID, IdempotencyKey: strings.TrimSpace(request.IdempotencyKey)})
			if err != nil {
				result.Status = "failed"
				break
			}
			result.Output = actionResult
			result.TrustClass = "effect_result"
			result.Status = "executed"
		}
	default:
		return result, apperror.New(apperror.KindForbidden, "agent.tool.not_allowed", nil, nil)
	}
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return result, apperror.New(apperror.KindUnavailable, "agent.tool.timeout", err, nil)
		}
		return result, err
	}
	encoded, encodeErr := json.Marshal(map[string]any{"output": result.Output, "proposal": result.Proposal, "trust_class": result.TrustClass})
	maxOutput := authorization.Task.ExecutionLimits.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = 64 * 1024
	}
	if encodeErr != nil || len(encoded) > maxOutput {
		return result, apperror.New(apperror.KindBadRequest, "agent.tool.output_invalid", encodeErr, nil)
	}
	return result, nil
}

func agentProposalDraft(actionKey, objectKey, recordID string, input map[string]any, source, reference string, metadata map[string]any) map[string]any {
	return map[string]any{
		"title": "Agent action proposal: " + strings.TrimSpace(actionKey), "source": strings.TrimSpace(source), "reference": strings.TrimSpace(reference),
		"proposed": map[string]any{"action_binding": map[string]any{
			"action_key": strings.TrimSpace(actionKey), "object_key": strings.TrimSpace(objectKey), "record_id": strings.TrimSpace(recordID),
			"data": agentToolMap(input), "guarded_write": true,
		}},
		"metadata": metadata,
	}
}

func maxAgentToolCalls(task agentsdk.AgentTaskDefinition) int {
	if task.ExecutionLimits.MaxToolCalls > 0 {
		return task.ExecutionLimits.MaxToolCalls
	}
	return 20
}

func agentToolString(input map[string]any, key string) string {
	value, exists := input[key]
	if !exists || value == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(value))
}
func agentToolMap(value any) map[string]any {
	if typed, ok := value.(map[string]any); ok {
		return typed
	}
	return map[string]any{}
}
