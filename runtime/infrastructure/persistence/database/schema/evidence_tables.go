package schema

import (
	"context"
	"fmt"

	ormschema "github.com/domainry/domainry-orm/schema"
)

func ensureEvidenceTables(ctx context.Context, s Store, tables map[string][]string) error {
	for _, table := range sortedRuntimeSchemaTables(tables) {
		if _, err := s.SchemaDB().ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+s.TableIdentifier(table)+" ("+quotedColumnDefinitions(s, tables[table], runtimeEntityColumns(table)...)+")"); err != nil {
			return fmt.Errorf("create %s: %w", table, err)
		}
	}
	if _, selected := tables["_publication_outbox"]; selected {
		if err := ensurePublicationTraceExecutionColumn(ctx, s); err != nil {
			return err
		}
	}
	indexes := []struct {
		name    string
		table   string
		columns []string
		unique  bool
	}{
		{name: "uniq_action_assurance_grant_id", table: "_action_assurance_grants", columns: []string{"grant_id"}, unique: true},
		{name: "uniq_automation_run_id", table: "_automation_runs", columns: []string{"run_id"}, unique: true},
		{name: "uniq_runtime_publication_message_id", table: "_publication_outbox", columns: []string{"message_id"}, unique: true},
		{name: "uniq_workflow_execution_id", table: WorkflowExecutionsTable, columns: []string{"execution_id"}, unique: true},
		{name: "uniq_runtime_release_cohort_key", table: "_release_cohorts", columns: []string{"cohort_key"}, unique: true},
		{name: "uniq_runtime_release_instance_id", table: "_release_instances", columns: []string{"instance_id"}, unique: true},
		{name: "idx_runtime_publication_destination", table: "_publication_outbox", columns: []string{"publication_type", "workspace_id", "connector_key", "status"}},
		{name: "idx_runtime_publication_due", table: "_publication_outbox", columns: []string{"publication_type", "status", "next_attempt_at", "lease_expires_at", "created_at"}},
		{name: "idx_runtime_publication_operation", table: "_publication_outbox", columns: []string{"workspace_id", "operation_id"}},
		{name: "idx_runtime_publication_trace_execution", table: "_publication_outbox", columns: []string{"workspace_id", "trace_execution_id"}},
		{name: "uniq_runtime_publication_dedup", table: "_publication_outbox", columns: []string{"workspace_id", "publication_type", "connector_key", "connection_key", "operation", "dedup_key"}, unique: true},

		{name: "uniq_runtime_notification_publication_source", table: "_publication_outbox", columns: []string{"publication_type", "workspace_id", "application_key", "source_event_id", "connector_key", "connection_key", "operation", "dedup_key"}, unique: true},
		{name: "uniq_automation_run_idempotency", table: "_automation_runs", columns: []string{"workspace_id", "run_kind", "idempotency_key"}, unique: true},
		{name: "idx_automation_run_rule", table: "_automation_runs", columns: []string{"workspace_id", "run_kind", "rule_key", "created_at"}},
		{name: "idx_automation_run_record", table: "_automation_runs", columns: []string{"workspace_id", "run_kind", "object_key", "record_id", "created_at"}},
		{name: "idx_automation_run_status", table: "_automation_runs", columns: []string{"workspace_id", "run_kind", "status", "created_at"}},
		{name: "idx_automation_run_lease", table: "_automation_runs", columns: []string{"run_kind", "status", "lease_expires_at"}},
		{name: "uniq_action_assurance_token_hash", table: "_action_assurance_grants", columns: []string{"token_hash"}, unique: true},
		{name: "idx_action_assurance_binding", table: "_action_assurance_grants", columns: []string{"workspace_id", "user_id", "action_key", "object_key", "record_id"}},
		{name: "idx_action_assurance_expiry", table: "_action_assurance_grants", columns: []string{"expires_at", "consumed_at"}},
		{name: "idx_workflow_execution_process", table: WorkflowExecutionsTable, columns: []string{"workspace_id", "process_id", "node_id", "status"}},
		{name: "idx_workflow_execution_operation", table: WorkflowExecutionsTable, columns: []string{"workspace_id", "operation_id"}},
		{name: "idx_runtime_release_instance_expiry", table: "_release_instances", columns: []string{"lease_expires_at"}},
		{name: "idx_runtime_release_instance_cohort", table: "_release_instances", columns: []string{"generation", "combination_sha256"}},
	}
	for _, index := range indexes {
		if _, selected := tables[index.table]; !selected {
			continue
		}
		if err := s.CreateIndexIfMissing(ctx, index.table, index.name, index.unique, index.columns...); err != nil {
			return fmt.Errorf("create %s: %w", index.name, err)
		}
	}
	return nil
}

func ensurePublicationTraceExecutionColumn(ctx context.Context, s Store) error {
	const tableName = "_publication_outbox"
	definition := ormschema.Column("trace_execution_id", ormschema.Text()).NotNull().DefaultValue("")
	if s.Driver() == "mysql" {
		definition = ormschema.Column("trace_execution_id", ormschema.Varchar(191)).ASCIIKey().NotNull().DefaultValue("")
	}
	ensurer, ok := s.(interface {
		EnsureRuntimeColumn(context.Context, string, string, ormschema.ColumnDefinition) error
	})
	if !ok {
		return nil
	}
	return ensurer.EnsureRuntimeColumn(ctx, tableName, "trace_execution_id", definition)
}
