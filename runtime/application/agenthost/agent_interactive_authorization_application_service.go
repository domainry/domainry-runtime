package agenthost

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	invocationcontract "github.com/domainry/domainry-runtime/runtime/domain/invocation/contract"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

type AgentInteractiveAuthorization struct {
	Context                      agentsdk.GlobalContext
	Principal                    principalmodel.Principal
	Agent                        agentsdk.AgentSchema
	Candidates                   []agentsdk.RouteCandidate
	ReadableFields               []string
	AllowedTools, AllowedActions []string
	VisibleFields                map[string][]string
}

func (s *AgentAuthorizationApplicationService) AuthorizeInteractive(ctx context.Context, stored agentsdk.GlobalContext, principal principalmodel.Principal) (AgentInteractiveAuthorization, error) {
	if s == nil || s.schema == nil {
		return AgentInteractiveAuthorization{}, apperror.New(apperror.KindUnavailable, "agent.authorization.schema_unavailable", nil, nil)
	}
	resolved, err := s.ResolveGlobalContext(ctx, GlobalAgentContextRequest{
		Principal: principal, EntrypointKey: stored.EntrypointKey, RouteKey: stored.RouteKey,
		ObjectKey: stored.ObjectKey, RecordID: stored.RecordID, SelectedRecordIDs: stored.SelectedRecordIDs, Locale: stored.Locale, Timezone: stored.Timezone,
		AvailableOperationIDs: stored.AvailableOperations,
	})
	if err != nil {
		return AgentInteractiveAuthorization{}, err
	}
	if strings.TrimSpace(stored.ContextRevision) != "" && stored.ContextRevision != resolved.ContextRevision {
		return AgentInteractiveAuthorization{}, agentAuthorizationError("agent.authorization.context_stale", resolved.Principal.AuthorizationRevision)
	}
	livePrincipal, err := resolveIdentitySDKPrincipal(ctx, s.principals, resolved.Principal.UserID, resolved.Principal.RoleKey)
	if err != nil {
		return AgentInteractiveAuthorization{}, err
	}
	if !livePrincipal.Known || livePrincipal.WorkspaceID != resolved.Principal.WorkspaceID {
		return AgentInteractiveAuthorization{}, agentAuthorizationError("agent.authorization.execution_principal_inactive", livePrincipal.AuthorizationRevision)
	}
	full, visible := fullAgentSchema(ctx, s.schema), s.schema.SchemaForPrincipal(ctx, livePrincipal)
	assignment, found := findAgentEntrypoint(full.AgentEntrypoints, resolved.EntrypointKey)
	if !found || assignment.AgentKey != resolved.AgentKey {
		return AgentInteractiveAuthorization{}, agentAuthorizationError("agent.authorization.entrypoint_denied", livePrincipal.AuthorizationRevision)
	}
	agent, found := findInteractiveAgent(visible.Agents, resolved.AgentKey)
	if !found {
		return AgentInteractiveAuthorization{}, agentAuthorizationError("agent.authorization.agent_unpublished", livePrincipal.AuthorizationRevision)
	}
	allowedRouteTypes := agentStringSet(assignment.RoutingContract.AllowedRouteTypes)
	candidates := []agentsdk.RouteCandidate{}
	if allowedRouteTypes[agentsdk.AgentRouteInteractiveQuery] {
		candidates = append(candidates, agentsdk.RouteCandidate{RouteType: agentsdk.AgentRouteInteractiveQuery, TargetKey: agent.Key, Version: agent.Version})
	}
	if allowedRouteTypes[agentsdk.AgentRouteTask] {
		for _, task := range visible.AgentTasks {
			if task.Enabled && agentContains(resolved.AllowedTaskKeys, task.Key) {
				candidates = append(candidates, boundedInteractiveInputRouteCandidate(agentsdk.RouteCandidate{
					RouteType: agentsdk.AgentRouteTask, TargetKey: task.Key, Version: task.Version,
					InputSchema: cloneAgentHostMap(task.InputSchema),
				}))
			}
		}
	}
	if allowedRouteTypes[agentsdk.AgentRouteWorkflow] {
		for _, workflow := range visible.Workflows {
			if workflow.Enabled && agentContains(resolved.AllowedWorkflowKeys, workflow.Key) {
				version := strings.TrimSpace(workflow.DefinitionVersionID)
				if version == "" && workflow.PublishedVersion > 0 {
					version = strconv.Itoa(workflow.PublishedVersion)
				}
				candidates = append(candidates, boundedInteractiveInputRouteCandidate(agentsdk.RouteCandidate{
					RouteType: agentsdk.AgentRouteWorkflow, TargetKey: workflow.Key, Version: version,
					InputSchema: invocationcontract.WorkflowPayloadJSONSchema(workflow),
				}))
			}
		}
	}
	if allowedRouteTypes[agentsdk.AgentRouteProposal] {
		for _, operation := range resolved.AvailableOperations {
			if strings.HasPrefix(operation, "action:") {
				candidates = append(candidates, interactiveProposalRouteCandidate(visible, resolved.ObjectKey, strings.TrimPrefix(operation, "action:")))
			}
		}
	}
	allowedActions := []string{}
	for _, operation := range resolved.AvailableOperations {
		if strings.HasPrefix(operation, "action:") {
			allowedActions = append(allowedActions, strings.TrimPrefix(operation, "action:"))
		}
	}
	visibleFields := map[string][]string{}
	for _, object := range visible.Objects {
		if object.Key != resolved.ObjectKey {
			continue
		}
		for _, field := range object.Fields {
			visibleFields[object.Key] = append(visibleFields[object.Key], field.Key)
		}
		visibleFields[object.Key] = agentUniqueStrings(visibleFields[object.Key])
	}
	return AgentInteractiveAuthorization{
		Context: resolved, Principal: livePrincipal, Agent: agent, Candidates: candidates,
		ReadableFields: boundedInteractiveReadableFields(visibleFields[resolved.ObjectKey]),
		AllowedTools:   agentToolsForInteractiveAgent(visible, agent), AllowedActions: allowedActions, VisibleFields: visibleFields,
	}, nil
}

// Publish only a complete field set. An omitted oversized set remains
// discoverable through business_catalog; truncation would make missing fields
// look unauthorized and could produce an incorrect denial.
func boundedInteractiveReadableFields(fields []string) []string {
	fields = agentUniqueStrings(fields)
	raw, err := json.Marshal(fields)
	if err != nil || len(raw) > agentsdk.AgentRouteCandidateMaxBytes {
		return nil
	}
	return fields
}

func findInteractiveAgent(agents []agentsdk.AgentSchema, key string) (agentsdk.AgentSchema, bool) {
	for _, agent := range agents {
		if strings.TrimSpace(agent.Key) == strings.TrimSpace(key) {
			return agent, true
		}
	}
	return agentsdk.AgentSchema{}, false
}

// Proposal candidates carry only schema already visible to the current
// principal and only when the available Action belongs to the exact current
// object. These hints avoid asking the model to rediscover facts Runtime just
// authorized. They remain planning data: route validation, proposal creation,
// Action authorization and payload validation still run independently.
func interactiveProposalRouteCandidate(snapshot appschemamodel.ApplicationSchemaSnapshot, objectKey, actionKey string) agentsdk.RouteCandidate {
	objectKey, actionKey = strings.TrimSpace(objectKey), strings.TrimSpace(actionKey)
	candidate := agentsdk.RouteCandidate{RouteType: agentsdk.AgentRouteProposal, TargetKey: actionKey}
	for _, action := range snapshot.Actions {
		if strings.TrimSpace(action.Key) != actionKey || strings.TrimSpace(action.ObjectKey) != objectKey || objectKey == "" {
			continue
		}
		candidate.ObjectKey = objectKey
		if action.PayloadFields != nil {
			candidate.InputSchema = invocationcontract.PayloadJSONSchema(businessActionPayloadFields(action), action.Defaults)
		}
		for _, object := range snapshot.Objects {
			if strings.TrimSpace(object.Key) != objectKey {
				continue
			}
			fields := make([]string, 0, len(object.Fields))
			for _, field := range object.Fields {
				fields = append(fields, field.Key)
			}
			candidate.ReadableFields = agentUniqueStrings(fields)
			break
		}
		break
	}
	return boundedInteractiveProposalRouteCandidate(candidate)
}

// Keep the full principal-visible hint set when it fits the shared context
// contract. If it does not, preserve complete subsets rather than truncating a
// field list and making an incomplete list look authoritative. Missing subsets
// remain discoverable through business_catalog.
func boundedInteractiveProposalRouteCandidate(candidate agentsdk.RouteCandidate) agentsdk.RouteCandidate {
	if raw, err := json.Marshal(candidate); err == nil && len(raw) <= agentsdk.AgentRouteCandidateMaxBytes {
		return candidate
	}
	schemaOnly := candidate
	schemaOnly.ReadableFields = nil
	if raw, err := json.Marshal(schemaOnly); err == nil && len(raw) <= agentsdk.AgentRouteCandidateMaxBytes {
		return schemaOnly
	}
	fieldsOnly := candidate
	fieldsOnly.InputSchema = nil
	if raw, err := json.Marshal(fieldsOnly); err == nil && len(raw) <= agentsdk.AgentRouteCandidateMaxBytes {
		return fieldsOnly
	}
	return agentsdk.RouteCandidate{RouteType: candidate.RouteType, TargetKey: candidate.TargetKey, Version: candidate.Version, ObjectKey: candidate.ObjectKey}
}

// Task and workflow candidates publish only the principal-visible invocation
// schema already owned by their registered definition. The route remains
// planning data and is reauthorized and revalidated before dispatch. If the
// complete schema cannot fit the shared candidate bound, omit it rather than
// publishing a misleading partial contract.
func boundedInteractiveInputRouteCandidate(candidate agentsdk.RouteCandidate) agentsdk.RouteCandidate {
	if raw, err := json.Marshal(candidate); err == nil && len(raw) <= agentsdk.AgentRouteCandidateMaxBytes {
		return candidate
	}
	candidate.InputSchema = nil
	return candidate
}

func agentToolsForInteractiveAgent(snapshot appschemamodel.ApplicationSchemaSnapshot, agent agentsdk.AgentSchema) []string {
	tools := append([]string(nil), agent.Tools...)
	skills := agentStringSet(agent.SkillKeys)
	for _, skill := range snapshot.Skills {
		if skills[strings.TrimSpace(skill.Key)] {
			tools = append(tools, skill.AllowedTools...)
		}
	}
	return agentUniqueStrings(tools)
}
