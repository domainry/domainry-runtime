package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/idempotency"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	recordstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
	workflowstore "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/workflow"
	access "github.com/domainry/domainry-runtime/testsupport/identitysdkfixture"
)

func waitingFlow(seconds int64) definitionmodel.WorkflowSchema {
	w := callbackFlow()
	w.InputFields = []definitionmodel.WorkflowInputField{{Key: "equipment", Type: "text", Required: true}, {Key: "wait_execution_id", Type: "text"}, {Key: "customer", Type: "text"}}
	w.Graph.Nodes = append(w.Graph.Nodes, definitionmodel.WorkflowGraphNode{ID: "service_response", Type: "wait_event", Contract: &definitionmodel.WorkflowNodeContract{
		WaitEvent: &definitionmodel.WorkflowEventWaitContract{MappingKey: "service_response", Provider: "support", EventType: "repaired", CorrelationField: "equipment", TimeoutSeconds: seconds},
	}})
	w.Graph.Edges = []definitionmodel.WorkflowGraphEdge{{ID: "begin", Source: "start", Target: "service_response"}}
	for _, branch := range []string{"received", "timeout"} {
		w.Graph.Nodes = append(w.Graph.Nodes, definitionmodel.WorkflowGraphNode{ID: branch, Type: "condition", Contract: &definitionmodel.WorkflowNodeContract{Condition: &definitionmodel.WorkflowConditionContract{Type: "always"}}})
		w.Graph.Edges = append(w.Graph.Edges, definitionmodel.WorkflowGraphEdge{ID: "on_" + branch, Source: "service_response", Target: branch, Branch: branch})
	}
	return w
}

func startWaiting(t *testing.T, h callbackHost) (integrationsdk.TriggerRequest, string) {
	t.Helper()
	start := callbackRequest()
	r, err := h.sink.Trigger(t.Context(), start)
	if err != nil || r.Status != "waiting" {
		t.Fatalf("start: %+v %v", r, err)
	}
	exec, found, err := workflowstore.NewWorkflowWorkerStore(h.store).GetExecution(t.Context(), start.TenantID, r.ExecutionID)
	if err != nil || !found || exec.ProcessID == "" {
		t.Fatalf("workflow execution: %v %v", err, exec)
	}
	signal := callbackRequest()
	signal.EventID = "result-1"
	signal.MappingKey = "service_response"
	signal.IdempotencyKey = signal.EventID + ":" + signal.MappingKey
	signal.Source.EventType = "repaired"
	signal.Target.Input = map[string]any{"wait_execution_id": r.ExecutionID, "equipment": "scanner"}
	return signal, exec.ProcessID
}

func callbackWorker() principalmodel.Principal {
	p := principalmodel.NewSystemPrincipal("workflow-worker", principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "process workflow event continuations"))
	p.TenantID = "tenant-primary"
	return p
}

func checkContinuation(t *testing.T, h callbackHost, pid, branch string) {
	t.Helper()
	worker := callbackWorker()
	result, err := h.workflows.ProcessDueWorkflowContinuations(t.Context(), 10, worker)
	if err != nil || result.Processed != 1 || len(result.Executions) != 1 || result.Executions[0].Status != "completed" {
		t.Fatalf("continuation failed: %+v %v", result, err)
	}
	store := workflowstore.NewWorkflowProcessStore(h.store)
	flows, err := store.ListProcesses(t.Context(), worker.TenantID, workflowmodel.WorkflowProcessFilter{WorkflowKey: callbackFlow().Key})
	if err != nil || len(flows) != 1 || flows[0].ProcessID != pid || flows[0].Status != "completed" {
		t.Fatalf("unexpected process: %+v %v", flows, err)
	}
	nodes, err := store.ListNodes(t.Context(), worker.TenantID, pid)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, n := range nodes {
		seen[n.NodeID] = n.Status
	}
	if len(nodes) != 3 || seen[branch] != "success" || seen["service_response"] != branch {
		t.Fatalf("wrong branch: %+v", seen)
	}
	if more, err := h.workflows.ProcessDueWorkflowContinuations(t.Context(), 10, worker); err != nil || more.Processed != 0 {
		t.Fatalf("double progression: %+v %v", more, err)
	}
}

func TestIntegrationCallbackWaitRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wait.db")
	w := waitingFlow(60)
	h := openCallbackHost(t, path, w)
	signal, pid := startWaiting(t, h)
	ref := signal.Target.Input["wait_execution_id"]
	for _, change := range []func(*integrationsdk.TriggerRequest){
		func(r *integrationsdk.TriggerRequest) { r.Target.Input["equipment"] = "other" },
		func(r *integrationsdk.TriggerRequest) { r.Target.Input["wait_execution_id"] = "unrelated" },
		func(r *integrationsdk.TriggerRequest) { delete(r.Target.Input, "wait_execution_id") },
		func(r *integrationsdk.TriggerRequest) { r.Principal.OwnerUserID = "former" },
		func(r *integrationsdk.TriggerRequest) {
			r.Principal = integrationsdk.TriggerPrincipal{ActorID: "source-owner", RoleKey: "other"}
		},
		func(r *integrationsdk.TriggerRequest) { r.TenantID = "tenant-2" },
		func(r *integrationsdk.TriggerRequest) { r.Source.EventType = "untrusted" },
		func(r *integrationsdk.TriggerRequest) { r.Source.Provider = "other" },
		func(r *integrationsdk.TriggerRequest) { r.MappingKey = "obsolete" },
	} {
		bad := signal
		bad.Target.Input = map[string]any{"wait_execution_id": ref, "equipment": "scanner"}
		change(&bad)
		if r, err := h.sink.Trigger(t.Context(), bad); err == nil || r.ExecutionID != "" {
			t.Fatalf("unbound callback: %+v", r)
		}
	}
	if _, err := h.workflows.ResumeTimerNode(t.Context(), signal.TenantID, pid, "service_response", callbackWorker()); apperror.CodeOf(err) != "backend.workflow.event_not_due" {
		t.Fatalf("early timer: %v", err)
	}
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	h = openCallbackHost(t, path, w)
	r, err := h.sink.Trigger(t.Context(), signal)
	if err != nil || r.Status != "accepted" || r.ExecutionID == "" {
		t.Fatalf("resume: %+v %v %v %v", r, err, apperror.ParamsOf(err), errors.Unwrap(err))
	}
	if err = h.store.Close(); err != nil {
		t.Fatal(err)
	}
	h = openCallbackHost(t, path, w)
	checkContinuation(t, h, pid, "received")
	if replay, err := h.sink.Trigger(t.Context(), signal); err != nil || replay.ExecutionID != r.ExecutionID {
		t.Fatalf("replay: %+v %v", replay, err)
	}
	signal.Target.Input["extra"] = "changed"
	if _, err := h.sink.Trigger(t.Context(), signal); apperror.CodeOf(err) != idempotency.ErrorCodeKeyReused {
		t.Fatalf("conflicting replay: %v", err)
	}
	drainEventTimer(t, h, signal.TenantID, time.Now().Add(2*time.Minute))
}

func TestIntegrationCallbackWaitTimeout(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "timeout.db"), waitingFlow(1))
	signal, pid := startWaiting(t, h)
	time.Sleep(time.Second)
	if _, err := h.sink.Trigger(t.Context(), signal); apperror.CodeOf(err) != "backend.workflow.event_expired" {
		t.Fatalf("late event: %v", err)
	}
	const count = 8
	start := make(chan struct{})
	late := make(chan error, count)
	for range count {
		go func() {
			<-start
			_, err := h.sink.Trigger(t.Context(), signal)
			late <- err
		}()
	}
	close(start)
	drainEventTimer(t, h, signal.TenantID, time.Now())
	for range count {
		if err := <-late; apperror.CodeOf(err) != "backend.workflow.event_expired" && apperror.CodeOf(err) != "backend.workflow.event_not_waiting" {
			t.Errorf("late signal raced past deadline: %v", err)
		}
	}
	checkContinuation(t, h, pid, "timeout")
}

func drainEventTimer(t *testing.T, h callbackHost, tenant string, at time.Time) {
	t.Helper()
	for _, want := range []int{1, 0} {
		got, err := h.timers.ProcessDueRecordTimers(t.Context(), tenant, at, 10, callbackWorker().SystemScope)
		if err != nil || got != want {
			t.Fatalf("drain timer: got %d want %d, %v %v", got, want, err, apperror.ParamsOf(err))
		}
	}
}

func callbackOwner() principalmodel.Principal {
	var p principalmodel.Principal
	p.UserID, p.TenantID, p.RoleKey, p.Known = "source-owner", "tenant-primary", "admin", true
	return p
}

func checkCancelledWait(t *testing.T, h callbackHost, signal integrationsdk.TriggerRequest, pid string) {
	t.Helper()
	if r, err := h.sink.Trigger(t.Context(), signal); apperror.CodeOf(err) != "backend.workflow.event_not_waiting" || r.ExecutionID != "" {
		t.Fatalf("cancelled callback: %+v %v", r, err)
	}
	drainEventTimer(t, h, signal.TenantID, time.Now().Add(2*time.Minute))
	if more, err := h.workflows.ProcessDueWorkflowContinuations(t.Context(), 10, callbackWorker()); err != nil || more.Processed != 0 {
		t.Fatalf("progressed after cancellation: %+v %v", more, err)
	}
	repo := workflowstore.NewWorkflowProcessStore(h.store)
	p, ok, err := repo.GetProcess(t.Context(), signal.TenantID, pid)
	if err != nil || !ok || p.Status != "cancelled" || len(p.CurrentNodeIDs) != 0 {
		t.Fatalf("cancellation lost: %+v %v", p, err)
	}
	nodes, err := repo.ListNodes(t.Context(), signal.TenantID, pid)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("cancelled process nodes: %+v %v", nodes, err)
	}
	for _, n := range nodes {
		if n.NodeID == "service_response" && n.Status != "cancelled" {
			t.Fatalf("waiting node survived cancellation: %s", n.Status)
		}
	}
}

func TestIntegrationCallbackWaitCancel(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "cancel.db"), waitingFlow(60))
	signal, pid := startWaiting(t, h)
	other := callbackOwner()
	other.UserID = "other"
	if _, err := h.workflows.CancelWorkflowProcess(t.Context(), pid, other); apperror.CodeOf(err) != "backend.workflow.process_cancel_denied" {
		t.Fatalf("non-owner cancellation: %v", err)
	}
	if _, err := h.workflows.ResumeTimerNode(t.Context(), signal.TenantID, pid, "service_response", callbackOwner()); apperror.CodeOf(err) != "backend.workflow.event_timer_denied" {
		t.Fatalf("non-worker timer: %v", err)
	}
	installer := callbackWorker()
	installer.SystemScope = principalmodel.NewSystemScope(principalmodel.SystemScopeInstallation, "initialize")
	if _, err := h.workflows.ResumeTimerNode(t.Context(), signal.TenantID, pid, "service_response", installer); apperror.CodeOf(err) != "backend.workflow.event_timer_denied" {
		t.Fatalf("installer used as timer worker: %v", err)
	}
	for _, tenant := range []string{"", "other"} {
		worker := callbackWorker()
		worker.TenantID = tenant
		if _, err := h.workflows.ResumeTimerNode(t.Context(), signal.TenantID, pid, "service_response", worker); apperror.CodeOf(err) != "backend.workflow.event_timer_denied" {
			t.Fatalf("timer tenant %q: %v", tenant, err)
		}
	}
	if _, err := h.workflows.CancelWorkflowProcess(t.Context(), pid, callbackOwner()); err != nil {
		t.Fatal(err)
	}
	checkCancelledWait(t, h, signal, pid)
}

// Race independent deliveries for the same wait. The timer must not win
// before the deadline. A simultaneous withdrawal may win instead of delivery.
func TestIntegrationCallbackWaitCompetes(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel_%t", cancel), func(t *testing.T) {
			h := openCallbackHost(t, filepath.Join(t.TempDir(), "compete.db"), waitingFlow(60))
			signal, pid := startWaiting(t, h)
			start := make(chan struct{})
			type result struct {
				name, id string
				err      error
			}
			const count = 8
			results := make(chan result, count+2)
			for i := range count {
				go func() {
					r := signal
					r.EventID = fmt.Sprintf("event-%d", i+100)
					r.IdempotencyKey = r.EventID + ":" + r.MappingKey
					<-start
					reply, err := h.sink.Trigger(t.Context(), r)
					results <- result{"signal", reply.ExecutionID, err}
				}()
			}
			go func() {
				<-start
				_, err := h.workflows.ResumeTimerNode(t.Context(), signal.TenantID, pid, "service_response", callbackWorker())
				results <- result{name: "timer", err: err}
			}()
			total := count + 1
			if cancel {
				total++
				go func() {
					<-start
					_, err := h.workflows.CancelWorkflowProcess(t.Context(), pid, callbackOwner())
					results <- result{name: "cancel", err: err}
				}()
			}
			close(start)
			winners := []string{}
			for range total {
				r := <-results
				code := apperror.CodeOf(r.err)
				switch r.name {
				case "timer":
					if r.err != nil && code != "backend.workflow.event_not_due" && code != "backend.workflow.event_not_waiting" {
						t.Errorf("timer: %v", r.err)
					}
					continue
				case "cancel":
					if r.err != nil && code != "backend.workflow.process_not_cancellable" && code != "backend.workflow.withdrawal_snapshot_changed" {
						t.Errorf("cancel: %v", r.err)
					}
				case "signal":
					if (r.err == nil) != (r.id != "") || (r.err != nil && code != "backend.workflow.event_not_waiting") {
						t.Errorf("signal: %+v %v", r, apperror.ParamsOf(r.err))
					}
				}
				if r.err == nil {
					winners = append(winners, r.name)
				}
			}
			if len(winners) != 1 {
				t.Fatalf("expected exactly one winner: %v", winners)
			}
			if winners[0] == "cancel" {
				checkCancelledWait(t, h, signal, pid)
			} else {
				checkContinuation(t, h, pid, "received")
			}
		})
	}
}

// Fail the last write in a real waiting process by colliding with its
// original execution ID. The callback must still be able to win afterwards.
func TestIntegrationCallbackWaitAtomicity(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "rollback.db"), waitingFlow(60))
	signal, pid := startWaiting(t, h)
	ctx, tenant := t.Context(), signal.TenantID
	processes := workflowstore.NewWorkflowProcessStore(h.store)
	p, found, err := processes.GetProcess(ctx, tenant, pid)
	if err != nil || !found {
		t.Fatal("missing waiting process", err)
	}
	nodes, err := processes.ListNodes(ctx, tenant, pid)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("load nodes: %+v %v", nodes, err)
	}
	var n workflowmodel.WorkflowNodeInstance
	for _, item := range nodes {
		if item.NodeType == "wait_event" {
			n = item
		}
	}
	if n.Status != "waiting" {
		t.Fatal("missing waiting node")
	}
	revision := p.UpdatedAt
	stamp := time.Now().UTC().Add(time.Second).Format(time.RFC3339Nano)
	p.Status, p.UpdatedAt, p.CurrentNodeIDs = "running", stamp, nil
	n.Status, n.CompletedAt = "timeout", stamp
	id := signal.Target.Input["wait_execution_id"].(string)
	commit := transactionmodel.WorkflowStateCommit{
		TenantID: tenant, ExpectedWaitingRevision: revision, Process: &p,
		UpdateNodes:      []workflowmodel.WorkflowNodeInstance{n},
		Events:           []workflowmodel.WorkflowProcessEvent{{EventID: "rollback-probe", ProcessID: pid, NodeID: n.NodeID, Event: "external_event_timeout", CreatedAt: stamp}},
		InsertExecutions: []workflowmodel.WorkflowExecution{{ExecutionID: id, WorkflowKey: p.WorkflowKey, ProcessID: pid, Trigger: "workflow_event_continuation", Status: "pending", CreatedAt: stamp, UpdatedAt: stamp}},
	}
	store := workflowstore.NewWorkflowDecisionStore(h.store)
	if err := store.CommitWorkflowState(ctx, commit); err == nil || errors.Is(err, workflowcontract.ErrWorkflowDecisionSnapshotChanged) {
		t.Fatalf("expected failed execution insert: %v", err)
	}
	after, found, err := processes.GetProcess(ctx, tenant, pid)
	if err != nil || !found || after.UpdatedAt != revision || after.Status != "waiting" {
		t.Fatalf("revision leaked: %+v %v", after, err)
	}
	events, err := processes.ListEvents(ctx, tenant, pid, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.EventID == "rollback-probe" {
			t.Fatal("audit event survived rollback")
		}
	}
	if _, err := h.sink.Trigger(ctx, signal); err != nil {
		t.Fatal("callback after rollback", err)
	}
	commit.InsertExecutions[0].ExecutionID = "stale-timeout"
	if err := store.CommitWorkflowState(ctx, commit); !errors.Is(err, workflowcontract.ErrWorkflowDecisionSnapshotChanged) {
		t.Fatalf("stale timeout could override receipt: %v", err)
	}
	checkContinuation(t, h, pid, "received")
}

func TestIntegrationCallbackWaitSameDelivery(t *testing.T) {
	h := openCallbackHost(t, filepath.Join(t.TempDir(), "same.db"), waitingFlow(60))
	signal, pid := startWaiting(t, h)
	start := make(chan struct{})
	const count = 8
	replies := make(chan integrationsdk.RuntimeExecutionReceipt, count)
	for range count {
		go func() {
			<-start
			r, err := h.sink.Trigger(t.Context(), signal)
			if err != nil {
				t.Errorf("same delivery: %v", err)
			}
			replies <- r
		}()
	}
	close(start)
	var id string
	for range count {
		r := <-replies
		if r.Status != "accepted" || r.ExecutionID == "" || id != "" && id != r.ExecutionID {
			t.Errorf("receipt changed: %q %+v", id, r)
		}
		id = r.ExecutionID
	}
	checkContinuation(t, h, pid, "received")
}

type revokedInitiator struct{}

func (revokedInitiator) Resolve(context.Context, identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
	return identitysdk.PrincipalResolution{}, nil
}

func TestIntegrationCallbackWaitRevocationBeforeContinuation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "revoked.db")
	flow := waitingFlow(60)
	h := openCallbackHost(t, path, flow)
	signal, pid := startWaiting(t, h)
	if _, err := h.sink.Trigger(t.Context(), signal); err != nil {
		t.Fatal(err)
	}
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	h = openCallbackHostWithIdentity(t, path, flow, revokedInitiator{})
	result, err := h.workflows.ProcessDueWorkflowContinuations(t.Context(), 10, callbackWorker())
	if err != nil || len(result.Executions) != 1 || result.Executions[0].LastError != "backend.workflow.initiator_identity_revoked" {
		t.Fatalf("worker executed as a revoked user: %+v %v", result, err)
	}
	nodes, err := workflowstore.NewWorkflowProcessStore(h.store).ListNodes(t.Context(), signal.TenantID, pid)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("branch executed after revocation: %+v %v", nodes, err)
	}
}

type dispatcherIdentity struct{ canOpen bool }

func (d dispatcherIdentity) Resolve(ctx context.Context, req identitysdk.PrincipalResolutionRequest) (identitysdk.PrincipalResolution, error) {
	p := callbackOwner()
	p.TenantID = requestcontext.TenantID(ctx)
	p.UserID = string(req.SubjectID)
	spec := access.Bundle{Key: "dispatcher", Permissions: []string{"work_order.read"}}
	if d.canOpen {
		spec.Permissions = append(spec.Permissions, "work_order.open")
	}
	spec.DataPolicies = access.DataPoliciesForPermissions(spec.Permissions, "all")
	for _, field := range []string{"customer", "equipment", "technician", "status", "revision"} {
		spec.FieldPolicies = append(spec.FieldPolicies, access.FieldPolicyFixture{ObjectKey: "work_order", FieldKey: field, Read: true, Write: true})
	}
	p = access.Attach(p, spec)
	return identitysdk.PrincipalResolution{Principal: p.Principal, AccessBundle: *p.AccessBundle}, nil
}

func TestIntegrationCallbackWaitBusinessAction(t *testing.T) {
	for _, grant := range []bool{true, false} {
		t.Run(fmt.Sprintf("open_%t", grant), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "action.db")
			flow := waitingFlow(60)
			flow.Graph.Nodes[2] = definitionmodel.WorkflowGraphNode{ID: "received", Type: "action", Contract: &definitionmodel.WorkflowNodeContract{
				Action: &definitionmodel.WorkflowBusinessActionNodeContract{
					ActionKey: "work_order.open", ObjectKey: "work_order", OnError: "fail",
					Input: map[string]any{"customer": "$payload.customer", "equipment": "$payload.equipment"},
				},
			}}
			h := openCallbackHostWithIdentity(t, path, flow, dispatcherIdentity{canOpen: true})
			signal, pid := startWaiting(t, h)
			// The follow-up event is allowed to select a branch, never to
			// change the customer on behalf of the original dispatcher.
			signal.Target.Input["customer"] = "forged"
			r, err := h.sink.Trigger(t.Context(), signal)
			if err != nil {
				t.Fatal(err)
			}
			if err := h.store.Close(); err != nil {
				t.Fatal(err)
			}
			h = openCallbackHostWithIdentity(t, path, flow, dispatcherIdentity{canOpen: grant})
			assertOrders := func(want int) {
				t.Helper()
				rows, err := recordstore.NewRecordStore(h.store).ListRecords(t.Context(), signal.TenantID, h.order, recordmodel.RecordListQuery{AuthorizationMode: recordmodel.RecordQueryAuthorizationUnrestricted})
				if err != nil || len(rows.Items) != want {
					t.Fatalf("want %d orders got %+v %v", want, rows, err)
				}
				if want == 1 && (rows.Items[0].Data["customer"] != "shop" || rows.Items[0].Data["equipment"] != "scanner") {
					t.Errorf("untrusted callback input: %+v", rows.Items[0])
				}
			}
			assertOrders(0)
			if !grant {
				result, err := h.workflows.ProcessDueWorkflowContinuations(t.Context(), 10, callbackWorker())
				if err != nil || len(result.Executions) != 1 || result.Executions[0].LastError != "backend.action.permission_denied" {
					t.Fatalf("missing grant: %+v %v", result, err)
				}
				assertOrders(0)
				return
			}
			checkContinuation(t, h, pid, "received")
			if again, err := h.sink.Trigger(t.Context(), signal); err != nil || r.ExecutionID != again.ExecutionID {
				t.Fatalf("business replay: %+v %v", again, err)
			}
			drainEventTimer(t, h, signal.TenantID, time.Now().Add(2*time.Minute))
			assertOrders(1)
		})
	}
}
