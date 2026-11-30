package projection

import (
	"strings"
	"testing"

	operationsmodel "github.com/domainry/domainry-runtime/runtime/domain/operations/model"
)

func TestOperationsDefinitionCatalogDeclaresCompleteOperationContract(t *testing.T) {
	definitions := OperationsDefinitions()
	if len(definitions) != 32 {
		t.Fatalf("operation definitions=%d", len(definitions))
	}
	seen := map[string]bool{}
	actionKeys := map[string]string{}
	retentionClasses := map[operationsmodel.OperationsRetentionClass]int{}
	for _, definition := range definitions {
		if seen[definition.Kind] {
			t.Errorf("duplicate kind %s", definition.Kind)
		}
		seen[definition.Kind] = true
		if strings.TrimSpace(definition.Kind) == "" || strings.TrimSpace(definition.Owner) == "" || strings.TrimSpace(definition.ActionKey) == "" || strings.TrimSpace(definition.ResourceType) == "" || len(definition.Preconditions) == 0 || strings.TrimSpace(definition.Idempotency) == "" || strings.TrimSpace(definition.AuditEvent) == "" || strings.TrimSpace(definition.ReceiptType) == "" {
			t.Errorf("incomplete definition: %#v", definition)
		}
		if previous := actionKeys[definition.ActionKey]; previous != "" {
			t.Errorf("operation %q reuses Action %q from %q", definition.Kind, definition.ActionKey, previous)
		}
		actionKeys[definition.ActionKey] = definition.Kind
		if definition.ExecutionScope != operationsmodel.OperationsExecutionWorkspace && definition.ExecutionScope != operationsmodel.OperationsExecutionSystem {
			t.Errorf("invalid execution scope: %#v", definition)
		}
		if len(definition.FailureSemantics) != 3 {
			t.Errorf("failure semantics incomplete: %#v", definition)
		}
		if strings.TrimSpace(definition.Retention.PolicyKey) == "" || definition.Retention.SucceededRetentionSeconds < definition.Retention.MinimumRetentionSeconds || definition.Retention.FailedRetentionSeconds < definition.Retention.MinimumRetentionSeconds {
			t.Errorf("retention incomplete: %#v", definition)
		}
		retentionClasses[definition.Retention.Class]++
	}
	if retentionClasses[operationsmodel.OperationsRetentionTechnical] != 3 || retentionClasses[operationsmodel.OperationsRetentionLegalAudit] != 29 {
		t.Fatalf("retention classes=%#v", retentionClasses)
	}
	for _, kind := range []string{"dead_letter.inspect", "bulk_operation.dry_run", "diagnostics.snapshot"} {
		definition, _ := OperationsDefinition(kind)
		if definition.Retention.Class != operationsmodel.OperationsRetentionTechnical || definition.Retention.PolicyKey != operationsTechnicalRetentionPolicy {
			t.Errorf("technical kind %s retention=%#v", kind, definition.Retention)
		}
	}
	for _, required := range []string{"workflow.execution.retry", "automation.rule.enable", "runtime.publication.retry", "agent.retry", "report.retry", "backup.create", "backup.restore", "retention.cleanup", "database.retirement.execute", "runtime.maintenance.enable", "worker.owner.pause", "runtime.instance.drain", "worker.lease.force_release", "dead_letter.retry", "bulk_operation.dry_run", "diagnostics.snapshot", "break_glass.enable"} {
		if !seen[required] {
			t.Errorf("missing operation definition %s", required)
		}
	}
	for _, requiredSystemKind := range []string{"backup.restore", "runtime.maintenance.enable", "worker.owner.pause", "runtime.instance.drain", "diagnostics.snapshot", "break_glass.enable"} {
		definition, found := OperationsDefinition(requiredSystemKind)
		if !found || definition.ExecutionScope != operationsmodel.OperationsExecutionSystem {
			t.Fatalf("operation %q must use system execution scope: %#v", requiredSystemKind, definition)
		}
	}
}

func TestWorkflowOperationsUseTheirExactEndpointActions(t *testing.T) {
	want := map[string]string{
		"workflow.process.retry":     "runtime.workflows.retry_ops_workflow_process",
		"workflow.process.resolve":   "runtime.workflows.resolve_ops_workflow_process",
		"workflow.execution.retry":   "runtime.workflows.retry_ops_workflow_execution",
		"workflow.execution.resolve": "runtime.workflows.resolve_ops_workflow_execution",
	}
	for kind, actionKey := range want {
		definition, found := OperationsDefinition(kind)
		if !found {
			t.Fatalf("missing operation definition %s", kind)
		}
		if definition.ActionKey != actionKey {
			t.Fatalf("%s action=%s want exact Action %s", kind, definition.ActionKey, actionKey)
		}
	}
	if _, found := OperationsDefinition("workflow.process.cancel"); found {
		t.Fatal("unexposed workflow process cancel must not remain as an Operations kind")
	}
}

func TestExternalOwnerOperationsAreNotProxiedByRuntime(t *testing.T) {
	for _, kind := range []string{
		"scheduler.job.run",
		"scheduler.definition.reschedule",
		"scheduler.run.retry",
		"scheduler.run.cancel",
		"scheduler.dead_letter.resolve",
		"scheduler.dead_letter.requeue",
		"agent.task.retry",
		"agent.task.cancel",
		"agent.task.resolve",
		"agent.task.reconcile",
		"integration.event.retry",
		"integration.event.replay",
		"integration.invocation.reconcile",
	} {
		if _, found := OperationsDefinition(kind); found {
			t.Errorf("external source-owner operation %q must not be exposed through Runtime Operations", kind)
		}
	}
}
