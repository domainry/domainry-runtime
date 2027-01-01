package workflow

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	agentsdk "github.com/domainry/domainry-agent-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	workflowpolicy "github.com/domainry/domainry-runtime/runtime/domain/workflow/policy"
)

func workflowProcessID(ctx context.Context, prefix string) string {
	_ = ctx
	canonicalPrefix, ok := map[string]string{
		"process":        "wfproc",
		"node":           "wfnode",
		"task":           "wftask",
		"event":          "wfevt",
		"step":           "wfstep",
		"execution":      "wfexec",
		"workflow-claim": "wfclaim",
	}[strings.TrimSpace(prefix)]
	if !ok {
		panic("workflow entity ID kind is not registered: " + prefix)
	}
	value, err := entityid.New(canonicalPrefix)
	if err != nil {
		panic(fmt.Sprintf("generate workflow %s ID: %v", prefix, err))
	}
	return value
}

func (e *WorkflowProcessEngine) executeAgentTaskNode(ctx context.Context, process *workflowmodel.WorkflowProcessInstance, node definitionmodel.WorkflowGraphNode, principal principalmodel.Principal) (string, bool, error) {
	if e == nil {
		return "", false, internalError("prepare Agent Task", fmt.Errorf("Agent Task dispatcher is required"))
	}
	if e.runtime == nil {
		return "", false, internalError("prepare Agent Task", fmt.Errorf("Agent Task dispatcher is required"))
	}
	if e.runtime.dependencies.StartAgentTask == nil {
		return "", false, internalError("prepare Agent Task", fmt.Errorf("Agent Task dispatcher is required"))
	}
	stateStore, ok := e.runtime.dependencies.Decisions.(workflowcontract.WorkflowStateStore)
	if !ok {
		return "", false, internalError("commit Agent Task", fmt.Errorf("workflow state store is required"))
	}
	if node.Contract == nil {
		return "", false, badRequest("backend.workflow.agent_task_contract_required", "node", node.ID)
	}
	if node.Contract.AgentTask == nil {
		return "", false, badRequest("backend.workflow.agent_task_contract_required", "node", node.ID)
	}
	contract := *node.Contract.AgentTask
	instance := e.newNodeInstance(ctx, process.TenantID, process.ProcessID, node, "waiting", workflowpolicy.WorkflowCloneMap(process.Variables), nil)
	nodeInstanceID, runID := workflowAgentTaskIdentity(process.ProcessID, node.ID, instance.Iteration)
	instance.NodeInstanceID = nodeInstanceID
	input := renderWorkflowRecordData(ctx, contract.Input, process.Variables, principal)
	instance.Input = workflowpolicy.WorkflowCloneMap(input)
	delete(instance.Input, workflowAgentEvidenceKey) // Task input cannot forge host completion evidence.
	instance.Input["agent_task_run_id"] = runID
	// Persist the exact workflow task identity before making the Agent task
	// runnable. A fast task may complete as soon as StartAgentTask returns; if
	// the waiting node is inserted afterwards, its terminal callback cannot be
	// matched to its node and the workflow is stranded even though the task succeeded.
	if err := stateStore.CommitWorkflowState(ctx, transactionmodel.WorkflowStateCommit{
		TenantID: process.TenantID, InsertNodes: []workflowmodel.WorkflowNodeInstance{instance},
	}); err != nil {
		return "", false, internalError("prepare Agent Task", err)
	}
	result, err := e.runtime.dependencies.StartAgentTask(ctx, WorkflowAgentTaskPreparation{
		RunID: runID, TenantID: process.TenantID, ProcessID: process.ProcessID, NodeInstanceID: instance.NodeInstanceID,
		NodeID: node.ID, Iteration: instance.Iteration, DefinitionVersionID: process.DefinitionVersionID, DefinitionSnapshotHash: process.DefinitionHash,
		Contract: contract, Input: input, Initiator: principal,
	})
	if err != nil {
		if saveErr := e.failPreparedAgentTaskNode(ctx, instance, serviceErrorCode(err)); saveErr != nil {
			return "", false, saveErr
		}
		if contract.OnError == "error_branch" {
			return "error", false, nil
		}
		return "", false, err
	}
	if result.Status != agentsdk.ProviderRunAccepted && result.Status != agentsdk.ProviderRunRunning {
		if saveErr := e.failPreparedAgentTaskNode(ctx, instance, "backend.workflow.agent_task_start_invalid"); saveErr != nil {
			return "", false, saveErr
		}
		if contract.OnError == "error_branch" {
			return "error", false, nil
		}
		return "", false, internalError("start Agent Task", fmt.Errorf("Agent capability returned status %q", result.Status))
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	event := workflowmodel.WorkflowProcessEvent{TenantID: process.TenantID, EventID: workflowProcessID(ctx, "event"), ProcessID: process.ProcessID, NodeID: node.ID, Event: "agent_task_waiting", ActorID: valueOrDefault(principal.UserID, "system"), Summary: node.Name, Metadata: map[string]any{"task_run_id": runID, "task_key": contract.TaskKey, "task_version": contract.TaskVersion, "agent_external_run_id": result.ExternalRunID}, CreatedAt: now}
	if err := stateStore.CommitWorkflowState(ctx, transactionmodel.WorkflowStateCommit{TenantID: process.TenantID, Events: []workflowmodel.WorkflowProcessEvent{event}}); err != nil {
		return "", false, internalError("record Agent Task dispatch", err)
	}
	if strings.TrimSpace(contract.OutputVariable) != "" {
		process.Variables["agent_task:"+node.ID+":output_variable"] = strings.TrimSpace(contract.OutputVariable)
	}
	return "waiting", true, nil
}

func (e *WorkflowProcessEngine) failPreparedAgentTaskNode(ctx context.Context, instance workflowmodel.WorkflowNodeInstance, code string) error {
	if e == nil || e.runtime == nil || e.runtime.dependencies.Processes == nil {
		return internalError("save Agent Task preparation failure", nil)
	}
	instance.Status = "configuration_error"
	instance.ErrorCode = strings.TrimSpace(code)
	instance.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := e.runtime.dependencies.Processes.UpdateNode(ctx, instance.TenantID, instance); err != nil {
		return internalError("save Agent Task preparation failure", err)
	}
	return nil
}

func workflowAgentTaskIdentity(processID, nodeID string, iteration int) (string, string) {
	seed := fmt.Sprintf("%s:%s:%d", strings.TrimSpace(processID), strings.TrimSpace(nodeID), iteration)
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(seed)))
	return workflowProcessID(context.Background(), "node"), "agent_task_" + hash[:24]
}

func (e *WorkflowProcessEngine) executeActionNode(ctx context.Context, process *workflowmodel.WorkflowProcessInstance, node definitionmodel.WorkflowGraphNode, principal principalmodel.Principal) (map[string]any, error) {
	contract := workflowpolicy.WorkflowBusinessActionNodeContract(node)
	actionKey := strings.TrimSpace(contract.ActionKey)
	if actionKey == "" || actionKey == "<nil>" {
		return nil, badRequest("backend.workflow.action_key_required", "node", node.ID)
	}
	objectKey := strings.TrimSpace(contract.ObjectKey)
	if objectKey == "" || objectKey == "<nil>" {
		objectKey = process.ObjectKey
	}
	recordID := workflowRenderedString(ctx, contract.RecordID, process.Variables, principal)
	if recordID == "" || recordID == "<nil>" {
		recordID = process.RecordID
	}
	actionPrincipal, err := NewWorkflowPrincipalResolver(e.runtime.dependencies.Principals, e.runtime.dependencies.WorkloadReleases).ResolveWorkflowPrincipalForExecution(ctx, process.DefinitionSnapshot, principal, workflowPrincipalExecutionForProcess(*process, process.ProcessID+":"+node.ID))
	if err != nil {
		return nil, err
	}
	input := renderWorkflowRecordData(ctx, contract.Input, process.Variables, actionPrincipal)
	maxAttempts := 1
	if contract.Retry != nil && contract.Retry.MaxAttempts > maxAttempts {
		maxAttempts = contract.Retry.MaxAttempts
	}
	// Keep transport retries for one node execution on the same idempotency
	// key, but advance the key after a durable failed node is recorded. This
	// allows an operator to retry a recovered approval after fixing the cause
	// of a terminal Action failure without replaying that failed receipt.
	nodeIteration := e.nextNodeIteration(ctx, process.TenantID, process.ProcessID, node.ID)
	actionIdempotencyKey := fmt.Sprintf("%s:%s:%d:%s", process.ProcessID, node.ID, nodeIteration, valueOrDefault(process.DefinitionHash, fmt.Sprint(process.DefinitionVersion)))
	var invocation WorkflowBusinessActionInvocationResult
	for attempt := 1; ; attempt++ {
		execCtx := ctx
		if execCtx == nil {
			return nil, context.Canceled
		}
		var cancel context.CancelFunc
		if contract.TimeoutSeconds > 0 {
			execCtx, cancel = context.WithTimeout(execCtx, time.Duration(contract.TimeoutSeconds)*time.Second)
		}
		invocation, err = e.runtime.dependencies.InvokeAction(execCtx, WorkflowBusinessActionInvocation{
			ActionKey: actionKey, ObjectKey: objectKey, RecordID: recordID, Input: input, Principal: actionPrincipal,
			Source: WorkflowBusinessActionSourceWorkflow, ProcessID: process.ProcessID, NodeID: node.ID,
			IdempotencyKey: actionIdempotencyKey,
		})
		if cancel != nil {
			cancel()
		}
		if err == nil || !invocation.Retryable || attempt == maxAttempts {
			break
		}
		e.appendEvent(ctx, process.TenantID, process.ProcessID, node.ID, "", "business_action_retry_scheduled", actionPrincipal.UserID, node.Name, map[string]any{"attempt": attempt, "max_attempts": maxAttempts, "error_code": invocation.ErrorCode})
	}
	if err != nil {
		return nil, err
	}
	resolvedRecordID := recordID
	if invocation.Record != nil && strings.TrimSpace(invocation.Record.RecordID) != "" {
		resolvedRecordID = invocation.Record.RecordID
	}
	output := workflowCloneActionOutput(invocation.Output)
	if output == nil {
		output = map[string]any{}
	}
	if data, ok := output["data"].(map[string]any); ok {
		for key, value := range workflowpolicy.WorkflowCloneMap(data) {
			if _, reserved := output[key]; !reserved {
				output[key] = value
			}
		}
	}
	output["action_key"] = actionKey
	output["record_id"] = resolvedRecordID
	output["invocation_id"] = invocation.InvocationID
	output["status"] = invocation.Status
	output["outbox_ids"] = invocation.OutboxIDs
	if contract.OutputVariable != "" {
		process.Variables[contract.OutputVariable] = output
	}
	return output, nil
}

func (e *WorkflowProcessEngine) appendEvent(ctx context.Context, tenantID, processID, nodeID, taskID, event, actorID, summary string, metadata map[string]any) {
	_ = e.runtime.dependencies.Processes.InsertEvent(ctx, tenantID, workflowmodel.WorkflowProcessEvent{TenantID: tenantID, EventID: workflowProcessID(ctx, "event"), ProcessID: processID, NodeID: nodeID, TaskID: taskID, Event: event, ActorID: valueOrDefault(actorID, "system"), Summary: summary, Metadata: workflowpolicy.WorkflowCloneMap(metadata), CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)})
}

func (e *WorkflowProcessEngine) failProcess(ctx context.Context, process workflowmodel.WorkflowProcessInstance, code, actorID string) (workflowmodel.WorkflowProcessInstance, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	process.Status = "configuration_error"
	process.ErrorCode = valueOrDefault(strings.TrimSpace(code), "backend.workflow.process_failed")
	process.UpdatedAt = now
	process.CompletedAt = now
	_ = e.runtime.dependencies.Processes.UpdateProcess(ctx, process.TenantID, process)
	e.appendEvent(ctx, process.TenantID, process.ProcessID, "", "", "process_failed", actorID, process.ErrorCode, nil)
	return process, badRequest(process.ErrorCode)
}

type WorkflowProcessRuntime struct {
	dependencies  WorkflowDependencies
	processEngine *WorkflowProcessEngine
}

func NewWorkflowProcessRuntime(dependencies WorkflowDependencies) *WorkflowProcessRuntime {
	runtime := &WorkflowProcessRuntime{dependencies: dependencies}
	runtime.processEngine = &WorkflowProcessEngine{runtime: runtime}
	return runtime
}

func (runtime *WorkflowProcessRuntime) ProcessEngine() *WorkflowProcessEngine {
	return runtime.processEngine
}

func (engine *WorkflowProcessEngine) DecisionRuntime() workflowcontract.WorkflowDecisionRuntime {
	return engine.runtime
}

func (e *WorkflowProcessEngine) ResumeTimerNode(ctx context.Context, tenantID, processID, nodeID string, principal principalmodel.Principal) (workflowmodel.WorkflowProcessInstance, error) {
	if err := workflowAuthorizeCommand(principal); err != nil {
		return workflowmodel.WorkflowProcessInstance{}, err
	}
	ctx = requestcontext.WithTenantID(ctx, tenantID)
	process, found, err := e.runtime.dependencies.Processes.GetProcess(ctx, tenantID, strings.TrimSpace(processID))
	if err != nil {
		return workflowmodel.WorkflowProcessInstance{}, internalError("get timer workflow process", err)
	}
	if !found {
		return workflowmodel.WorkflowProcessInstance{}, notFound("backend.workflow.process_not_found")
	}
	nodes, err := e.runtime.dependencies.Processes.ListNodes(ctx, tenantID, process.ProcessID)
	if err != nil {
		return workflowmodel.WorkflowProcessInstance{}, internalError("list timer workflow nodes", err)
	}
	var waiting *workflowmodel.WorkflowNodeInstance
	alreadyCompleted := false
	for index := range nodes {
		if nodes[index].NodeID == nodeID && nodes[index].Status == "waiting" {
			candidate := nodes[index]
			waiting = &candidate
		}
		if nodes[index].NodeID == nodeID && nodes[index].Status == "success" {
			alreadyCompleted = true
		}
	}
	if node, ok := workflowpolicy.WorkflowGraphNode(process.DefinitionSnapshot.Graph, nodeID); ok && node.Type == "wait_event" {
		if principal.SystemScope.Kind != principalmodel.SystemScopeRuntimeGlobal || !principal.SystemScope.Valid() || principal.TenantID != tenantID {
			return process, forbidden("backend.workflow.event_timer_denied")
		}
		// An acknowledged or cancelled wait leaves a harmless stale timeout.
		if waiting == nil || process.Status == "cancelled" {
			return process, nil
		}
		if _, err := e.commitEventWait(ctx, process, *waiting, "timeout", "", ""); err != nil {
			return process, err
		}
		process, _, err = e.runtime.dependencies.Processes.GetProcess(ctx, tenantID, process.ProcessID)
		return process, err
	}
	if alreadyCompleted {
		return process, nil
	}
	if process.Status != "waiting" || !containsWorkflowString(process.CurrentNodeIDs, nodeID) {
		return process, conflict("backend.workflow.timer_node_not_waiting")
	}
	if waiting == nil {
		return process, conflict("backend.workflow.timer_node_not_waiting")
	}
	continuationPrincipal, err := e.timerContinuationPrincipal(ctx, process, principal)
	if err != nil {
		return process, err
	}

	waiting.Status = "success"
	waiting.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if waiting.Output == nil {
		waiting.Output = map[string]any{}
	}
	waiting.Output["resumed"] = true
	// Claim the process revision before completing the timer or running its
	// next node. Withdrawal uses the same row and cannot lose to a stale resume.
	revisionStore, ok := e.runtime.dependencies.Processes.(workflowcontract.WorkflowProcessRevisionStore)
	if !ok {
		return process, internalError("workflow timer revision store unavailable", nil)
	}
	expectedUpdatedAt := process.UpdatedAt
	process.Status, process.UpdatedAt = "running", time.Now().UTC().Format(time.RFC3339Nano)
	claimed, err := revisionStore.ClaimWorkflowTimer(ctx, tenantID, process, *waiting, expectedUpdatedAt)
	if err != nil {
		return process, internalError("claim workflow timer process", err)
	}
	if !claimed {
		return process, conflict("backend.workflow.timer_node_not_waiting")
	}
	e.appendEvent(ctx, tenantID, process.ProcessID, nodeID, "", "timer_fired", continuationPrincipal.UserID, "workflow.event.timer.fired", nil)
	waitingNodes := workflowpolicy.WorkflowRemoveString(process.CurrentNodeIDs, nodeID)
	next := e.nextNodeIDs(process.DefinitionSnapshot.Graph, nodeID, "success")
	return e.runWithContext(ctx, process, next, waitingNodes, continuationPrincipal)
}

// timerContinuationPrincipal reauthorizes an inherited Workflow's original
// human initiator before a durable timer resumes it. The Record Timer worker is
// only the clock/lease owner; it must never become the actor for a later
// personal-account write. Workflows with an explicit run_as still resolve their
// managed workload principal at the Action node boundary.
func (e *WorkflowProcessEngine) timerContinuationPrincipal(ctx context.Context, process workflowmodel.WorkflowProcessInstance, worker principalmodel.Principal) (principalmodel.Principal, error) {
	if workflowpolicy.WorkflowRunAs(process.DefinitionSnapshot) != "" {
		return worker, nil
	}
	userID := strings.TrimSpace(process.InitiatorID)
	if userID == "" || userID == strings.TrimSpace(worker.UserID) {
		return worker, nil
	}
	return e.resolveWorkflowInitiator(ctx, process, worker)
}

func (e *WorkflowProcessEngine) resolveWorkflowInitiator(ctx context.Context, process workflowmodel.WorkflowProcessInstance, worker principalmodel.Principal) (principalmodel.Principal, error) {
	userID, roleKey := strings.TrimSpace(process.InitiatorID), strings.TrimSpace(process.InitiatorRoleKey)
	if userID == "" || roleKey == "" {
		return principalmodel.Principal{}, apperror.New(apperror.KindForbidden, "backend.workflow.initiator_identity_invalid", nil, nil)
	}
	if e == nil || e.runtime == nil || e.runtime.dependencies.Principals == nil {
		return principalmodel.Principal{}, apperror.New(apperror.KindUnavailable, "backend.workflow.execution_principal_unavailable", nil, nil)
	}
	resolution, err := e.runtime.dependencies.Principals.Resolve(requestcontext.WithTenantID(ctx, process.TenantID), identitysdk.PrincipalResolutionRequest{SubjectID: identitysdk.SubjectID(userID), RoleKey: roleKey})
	if err != nil {
		return principalmodel.Principal{}, err
	}
	resolution.Principal.AccessBundle = &resolution.AccessBundle
	principal := principalmodel.NewPrincipalFromIdentity(resolution.Principal, "")
	if !principal.Known || principal.AccessBundle == nil || strings.TrimSpace(principal.TenantID) != strings.TrimSpace(process.TenantID) || strings.TrimSpace(principal.UserID) != userID || strings.TrimSpace(principal.RoleKey) != roleKey {
		return principalmodel.Principal{}, apperror.New(apperror.KindForbidden, "backend.workflow.initiator_identity_revoked", nil, nil)
	}
	principal.RequestID = requestcontext.RequestIDOrNew(requestcontext.WithRequestID(ctx, worker.RequestID))
	principal.CausationID = worker.CausationID
	return principal, nil
}

func containsWorkflowString(values []string, expected string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) == strings.TrimSpace(expected) {
			return true
		}
	}
	return false
}

func workflowDecisionExecution(process workflowmodel.WorkflowProcessInstance, principal principalmodel.Principal, now string) workflowmodel.WorkflowExecution {
	return workflowmodel.WorkflowExecution{TenantID: process.TenantID, ExecutionID: workflowProcessID(context.Background(), "execution"), OperationID: process.OperationID, WorkflowKey: process.WorkflowKey, Name: process.WorkflowName, Trigger: "workflow_decision_continuation", Status: process.Status, ActionType: "workflow_graph", Action: workflowpolicy.WorkflowCloneMap(process.DefinitionSnapshot.Action), Payload: workflowpolicy.WorkflowCloneMap(process.Variables), Result: map[string]any{}, ProcessID: process.ProcessID, ObjectKey: process.ObjectKey, RecordID: process.RecordID, ActorID: principal.UserID, RunAs: workflowpolicy.WorkflowRunAs(process.DefinitionSnapshot), MaxAttempts: workflowpolicy.WorkflowMaxAttempts(process.DefinitionSnapshot), Message: "workflow.message.decisionCommitted", CreatedAt: process.CreatedAt, UpdatedAt: now}
}

func workflowDecisionEvent(ctx context.Context, processID, nodeID, taskID, event, actorID, summary string, metadata map[string]any, createdAt string) workflowmodel.WorkflowProcessEvent {
	return workflowmodel.WorkflowProcessEvent{EventID: workflowProcessID(ctx, "event"), ProcessID: processID, NodeID: nodeID, TaskID: taskID, Event: event, ActorID: valueOrDefault(actorID, "system"), Summary: summary, Metadata: workflowpolicy.WorkflowCloneMap(metadata), CreatedAt: createdAt}
}

func (engine *WorkflowProcessEngine) RunWithContext(ctx context.Context, process workflowmodel.WorkflowProcessInstance, queue, waiting []string, principal principalmodel.Principal) (workflowmodel.WorkflowProcessInstance, error) {
	if err := workflowAuthorizeCommand(principal); err != nil {
		return workflowmodel.WorkflowProcessInstance{}, err
	}
	return engine.runWithContext(ctx, process, queue, waiting, principal)
}

func (engine *WorkflowProcessEngine) ResolveAssignees(ctx context.Context, process workflowmodel.WorkflowProcessInstance, nodeID string, resolvers []definitionmodel.WorkflowAssigneeResolver, principal principalmodel.Principal) ([]ResolvedAssignee, error) {
	if err := workflowAuthorizeQuery(principal); err != nil {
		return nil, err
	}
	return engine.resolveWorkflowAssignees(ctx, process, nodeID, resolvers, principal)
}

func WorkflowDefinitionHash(workflow definitionmodel.WorkflowSchema) string {
	return workflowpolicy.WorkflowDefinitionHash(workflow)
}

func WorkflowGraphNode(graph *definitionmodel.WorkflowGraphSchema, nodeID string) (definitionmodel.WorkflowGraphNode, bool) {
	return workflowpolicy.WorkflowGraphNode(graph, nodeID)
}

func WorkflowProcessID(ctx context.Context, prefix string) string {
	return workflowProcessID(ctx, prefix)
}

func (e *WorkflowProcessEngine) recordFailedNode(ctx context.Context, process workflowmodel.WorkflowProcessInstance, node definitionmodel.WorkflowGraphNode, input map[string]any, nodeErr error, actorID string) {
	instance := e.newNodeInstance(ctx, process.TenantID, process.ProcessID, node, "failed", input, nil)
	instance.ErrorCode = serviceErrorCode(nodeErr)
	instance.CompletedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := e.runtime.dependencies.Processes.InsertNode(ctx, process.TenantID, instance); err != nil {
		return
	}
	e.appendEvent(ctx, process.TenantID, process.ProcessID, node.ID, "", "node_failed", actorID, instance.ErrorCode, map[string]any{"node_type": node.Type})
}
