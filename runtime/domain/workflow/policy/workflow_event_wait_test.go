package policy

import (
	"github.com/domainry/domainry-foundation/apperror"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	"testing"
)

func TestWorkflowEventWaitPolicy(t *testing.T) {
	type wait = definitionmodel.WorkflowEventWaitContract
	type node = definitionmodel.WorkflowGraphNode
	type edge = definitionmodel.WorkflowGraphEdge
	type contract = definitionmodel.WorkflowNodeContract
	valid := wait{MappingKey: "response", Provider: "support", EventType: "repaired", CorrelationField: "equipment", TimeoutSeconds: 10}
	graph := &definitionmodel.WorkflowGraphSchema{Version: 2, Nodes: []node{
		{ID: "start", Type: "trigger"},
		{ID: "wait", Type: "wait_event", Contract: &contract{WaitEvent: &valid}},
	}, Edges: []edge{{Source: "start", Target: "wait"}}}
	flow := definitionmodel.WorkflowSchema{Graph: graph}
	check := func(code string) {
		t.Helper()
		err := WorkflowValidateProcessGraph(flow)
		if code == "" && err != nil || code != "" && apperror.CodeOf(err) != code {
			t.Fatalf("want %q got %v", code, err)
		}
	}
	check("backend.workflow.event_trigger_required")
	flow.TriggerContract = &definitionmodel.WorkflowTriggerContract{Type: "manual"}
	check("backend.workflow.event_trigger_required")
	flow.TriggerContract.Type = "integration_event"
	check("")
	const bad = "backend.workflow.event_wait_invalid"
	for name, mutate := range map[string]func(*wait){
		"mapping":  func(w *wait) { w.MappingKey = "" },
		"provider": func(w *wait) { w.Provider = " support" },
		"type":     func(w *wait) { w.EventType = "" },
		"field":    func(w *wait) { w.CorrelationField = "" },
		"receipt":  func(w *wait) { w.CorrelationField = "wait_execution_id" },
		"envelope": func(w *wait) { w.CorrelationField = "integration_event_id" },
		"zero":     func(w *wait) { w.TimeoutSeconds = 0 },
		"negative": func(w *wait) { w.TimeoutSeconds = -1 },
		"overflow": func(w *wait) { w.TimeoutSeconds = 1 << 62 },
	} {
		t.Run(name, func(t *testing.T) {
			w := valid
			mutate(&w)
			graph.Nodes[1].Contract = &contract{WaitEvent: &w}
			if err := WorkflowValidateProcessGraph(flow); apperror.CodeOf(err) != bad {
				t.Fatalf("invalid wait accepted: %v", err)
			}
		})
	}
	graph.Nodes[1].Contract = nil
	check(bad)
	graph.Nodes[1].Contract = &contract{WaitEvent: &valid, Timer: &definitionmodel.WorkflowTimerNodeContract{DurationSeconds: 1}}
	check(bad)
	graph.Nodes[1].Contract = &contract{WaitEvent: &valid}
	graph.Nodes[0].Contract = graph.Nodes[1].Contract
	check(bad)
	graph.Nodes[0].Contract = nil
	graph.Nodes = append(graph.Nodes, node{ID: "next", Type: "wait_event", Contract: graph.Nodes[1].Contract})
	check(bad)
	graph.Nodes[2] = node{ID: "next", Type: "condition", Contract: &contract{Condition: &definitionmodel.WorkflowConditionContract{Type: "always"}}}
	graph.Edges = append(graph.Edges, edge{Source: "wait", Target: "next", Branch: "received"})
	const branches = "backend.workflow.event_wait_branches_invalid"
	check(branches)
	graph.Edges = append(graph.Edges, edge{Source: "wait", Target: "next", Branch: "timeout"})
	check("")
	graph.Edges = append(graph.Edges, edge{Source: "wait", Target: "next"})
	check(branches)
	graph.Edges[3].Branch = "unknown"
	check(branches)
}
