package workflow

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	"github.com/domainry/domainry-foundation/requestcontext"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	workflowpolicy "github.com/domainry/domainry-runtime/runtime/domain/workflow/policy"
)

const eventContinuation = "workflow_event_continuation"

func eventCorrelation(values map[string]any, field string) (string, bool) {
	v, ok := values[field].(string)
	return v, ok && v != "" && v == strings.TrimSpace(v)
}

// A verified Integration mapping identifies the wait, not the event payload.
// Never fall through to starting a new process for a stale callback.
func eventTarget(w definitionmodel.WorkflowSchema, payload map[string]any) (definitionmodel.WorkflowGraphNode, bool, error) {
	mapping, _ := eventCorrelation(payload, "integration_mapping_key")
	if w.Graph != nil {
		for _, n := range w.Graph.Nodes {
			if n.Type == "wait_event" && n.Contract != nil && n.Contract.WaitEvent != nil && n.Contract.WaitEvent.MappingKey == mapping {
				return n, true, nil
			}
		}
	}
	if _, reserved := payload["wait_execution_id"]; reserved {
		return definitionmodel.WorkflowGraphNode{}, false, forbidden("backend.workflow.event_mapping_denied")
	}
	return definitionmodel.WorkflowGraphNode{}, false, nil
}

func (s *WorkflowApplicationService) receiveIntegrationEvent(ctx context.Context, workflow definitionmodel.WorkflowSchema, target definitionmodel.WorkflowGraphNode, payload map[string]any, actor principalmodel.Principal, key string) (workflowmodel.WorkflowRunResult, error) {
	var empty workflowmodel.WorkflowRunResult
	id, ok := eventCorrelation(payload, "wait_execution_id")
	if !ok {
		return empty, badRequest("backend.workflow.event_execution_required")
	}
	ctx = requestcontext.WithTenantID(ctx, actor.TenantID)
	original, found, err := s.workerRepo.GetExecution(ctx, actor.TenantID, id)
	if err != nil {
		return empty, internalError("load original workflow execution", err)
	}
	denied := forbidden("backend.workflow.event_binding_denied")
	if !found || original.WorkflowKey != workflow.Key || original.Trigger != "integration_event" || original.ActorID != actor.UserID || original.ProcessID == "" {
		return empty, denied
	}
	p, found, err := s.processRepo.GetProcess(ctx, actor.TenantID, original.ProcessID)
	if err != nil {
		return empty, internalError("load waiting process", err)
	}
	if !found || p.TenantID != actor.TenantID || p.WorkflowKey != workflow.Key {
		return empty, denied
	}
	if p.InitiatorID != actor.UserID || p.InitiatorRoleKey == "" || p.InitiatorRoleKey != actor.RoleKey {
		return empty, denied
	}
	node, found := workflowpolicy.WorkflowGraphNode(p.DefinitionSnapshot.Graph, target.ID)
	if !found || node.Type != "wait_event" || node.Contract == nil || node.Contract.WaitEvent == nil || *node.Contract.WaitEvent != *target.Contract.WaitEvent {
		return empty, denied
	}
	w := node.Contract.WaitEvent
	correlation, valid := eventCorrelation(payload, w.CorrelationField)
	eventID, hasEvent := eventCorrelation(payload, "integration_event_id")
	if !valid || !hasEvent || payload["integration_provider"] != w.Provider || payload["integration_event_type"] != w.EventType {
		return empty, denied
	}
	instance, err := s.eventWaitNode(ctx, p, node.ID)
	if err != nil {
		return empty, err
	}
	expected, ok := eventCorrelation(instance.Input, w.CorrelationField)
	if !ok || expected != correlation {
		return empty, denied
	}
	command := workflowCommandKey("event.received", instance.NodeInstanceID, key, payload)
	if command == "" {
		return empty, badRequest("backend.workflow.event_payload_invalid")
	}
	if instance.Status == "received" {
		return eventReceipt(p, instance, command, eventID)
	}
	execution, err := s.processEngine.commitEventWait(ctx, p, instance, "received", command, eventID)
	if err != nil {
		// A concurrent delivery can finish between the read and the claim.
		// Re-read its receipt once, without ever issuing a second write.
		if apperror.CodeOf(err) == "backend.workflow.event_not_waiting" && instance.Status == "waiting" {
			latest, readErr := s.eventWaitNode(ctx, p, node.ID)
			if readErr != nil {
				return empty, readErr
			}
			if latest.NodeInstanceID == instance.NodeInstanceID && latest.Status == "received" {
				return eventReceipt(p, latest, command, eventID)
			}
		}
		return empty, err
	}
	return workflowmodel.WorkflowRunResult{WorkflowKey: p.WorkflowKey, Name: p.WorkflowName, Status: "accepted", Execution: execution}, nil
}

func (s *WorkflowApplicationService) eventWaitNode(ctx context.Context, p workflowmodel.WorkflowProcessInstance, nodeID string) (workflowmodel.WorkflowNodeInstance, error) {
	nodes, err := s.processRepo.ListNodes(ctx, p.TenantID, p.ProcessID)
	if err != nil {
		return workflowmodel.WorkflowNodeInstance{}, internalError("load event wait", err)
	}
	var current workflowmodel.WorkflowNodeInstance
	for _, n := range nodes {
		if n.NodeID == nodeID && n.NodeType == "wait_event" && n.Iteration >= current.Iteration {
			current = n
		}
	}
	if current.NodeInstanceID == "" {
		return current, conflict("backend.workflow.event_not_waiting")
	}
	return current, nil
}

func eventReceipt(p workflowmodel.WorkflowProcessInstance, n workflowmodel.WorkflowNodeInstance, command, eventID string) (workflowmodel.WorkflowRunResult, error) {
	if n.Output["event_id"] != eventID {
		return workflowmodel.WorkflowRunResult{}, conflict("backend.workflow.event_not_waiting")
	}
	if n.Output["command"] != command {
		return workflowmodel.WorkflowRunResult{}, conflict(idempotency.ErrorCodeKeyReused)
	}
	id, ok := eventCorrelation(n.Output, "continuation_id")
	if !ok {
		return workflowmodel.WorkflowRunResult{}, conflict(idempotency.ErrorCodeReceiptUnavailable)
	}
	execution := workflowmodel.WorkflowExecution{ExecutionID: id, ProcessID: p.ProcessID, WorkflowKey: p.WorkflowKey}
	return workflowmodel.WorkflowRunResult{WorkflowKey: p.WorkflowKey, Name: p.WorkflowName, Status: "accepted", Execution: execution}, nil
}

// Commit the branch, node result, audit event and worker continuation before
// acknowledging delivery. A callback never executes downstream business code.
func (e *WorkflowProcessEngine) commitEventWait(ctx context.Context, p workflowmodel.WorkflowProcessInstance, n workflowmodel.WorkflowNodeInstance, outcome, command, eventID string) (workflowmodel.WorkflowExecution, error) {
	var empty workflowmodel.WorkflowExecution
	if p.Status != "waiting" || n.Status != "waiting" || n.ProcessID != p.ProcessID || !containsWorkflowString(p.CurrentNodeIDs, n.NodeID) {
		return empty, conflict("backend.workflow.event_not_waiting")
	}
	deadline, _ := eventCorrelation(n.Output, "deadline")
	expires, err := time.Parse(time.RFC3339Nano, deadline)
	if err != nil {
		return empty, internalError("read event deadline", err)
	}
	now := time.Now().UTC()
	if outcome == "timeout" && now.Before(expires) {
		return empty, conflict("backend.workflow.event_not_due")
	}
	if outcome == "received" && !now.Before(expires) {
		return empty, conflict("backend.workflow.event_expired")
	}
	store, ok := e.runtime.dependencies.Decisions.(workflowcontract.WorkflowStateStore)
	if !ok {
		return empty, internalError("workflow event state store unavailable", nil)
	}
	revision, err := time.Parse(time.RFC3339Nano, p.UpdatedAt)
	if err != nil {
		return empty, internalError("read event process revision", err)
	}
	// Persistence compares millisecond revisions. Even immediate delivery
	// must advance the revision used by cancellation and the timer.
	if now.UnixMilli() <= revision.UnixMilli() {
		now = revision.Add(time.Millisecond)
	}
	stamp := now.Format(time.RFC3339Nano)
	expected := p.UpdatedAt
	p.Status, p.UpdatedAt = "running", stamp
	p.CurrentNodeIDs = workflowpolicy.WorkflowRemoveString(p.CurrentNodeIDs, n.NodeID)
	next := e.nextNodeIDs(p.DefinitionSnapshot.Graph, n.NodeID, outcome)
	resume := workflowmodel.WorkflowExecution{
		TenantID: p.TenantID, ExecutionID: workflowProcessID(ctx, "execution"), WorkflowKey: p.WorkflowKey, Name: p.WorkflowName,
		OperationID: p.OperationID, RunAs: workflowpolicy.WorkflowRunAs(p.DefinitionSnapshot),
		Trigger: eventContinuation, Status: "pending", ActionType: "workflow_graph", Action: workflowpolicy.WorkflowCloneMap(p.DefinitionSnapshot.Action),
		Payload: workflowpolicy.WorkflowCloneMap(p.Variables), Result: map[string]any{"resume_process_id": p.ProcessID, "resume_node_ids": next, "resume_explicit": true, "wait_outcome": outcome},
		ProcessID: p.ProcessID, NodeID: n.NodeID, ObjectKey: p.ObjectKey, RecordID: p.RecordID, ActorID: p.InitiatorID,
		IdempotencyKey: "event-wait:" + n.NodeInstanceID, MaxAttempts: workflowpolicy.WorkflowMaxAttempts(p.DefinitionSnapshot), CreatedAt: stamp, UpdatedAt: stamp,
	}
	n.Status, n.CompletedAt = outcome, stamp
	n.Output = workflowpolicy.WorkflowCloneMap(n.Output)
	n.Output["continuation_id"] = resume.ExecutionID
	if outcome == "received" {
		n.Output["event_id"], n.Output["command"] = eventID, command
	}
	event := workflowmodel.WorkflowProcessEvent{
		TenantID: p.TenantID, EventID: workflowProcessID(ctx, "event"), ProcessID: p.ProcessID, NodeID: n.NodeID, ActorID: p.InitiatorID,
		Event: "external_event_" + outcome, Summary: "workflow.event.external." + outcome,
		Metadata: map[string]any{"event_id": eventID, "continuation_id": resume.ExecutionID}, CreatedAt: stamp,
	}
	err = store.CommitWorkflowState(ctx, transactionmodel.WorkflowStateCommit{
		TenantID: p.TenantID, ExpectedWaitingRevision: expected, Process: &p, UpdateNodes: []workflowmodel.WorkflowNodeInstance{n},
		Events: []workflowmodel.WorkflowProcessEvent{event}, InsertExecutions: []workflowmodel.WorkflowExecution{resume},
	})
	if errors.Is(err, workflowcontract.ErrWorkflowDecisionSnapshotChanged) {
		return empty, conflict("backend.workflow.event_not_waiting")
	}
	if err != nil {
		return empty, internalError("commit event wait", err)
	}
	if wake := e.runtime.dependencies.WakeWorkflowContinuation; wake != nil {
		wake(p.TenantID, resume.ExecutionID)
	}
	return resume, nil
}
