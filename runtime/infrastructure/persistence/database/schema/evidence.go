package schema

import "context"

type EvidenceSchemaCapabilities struct {
	Workflow            bool
	Automation          bool
	Lifecycle           bool
	ReleaseCoordination bool
}

func FullEvidenceSchemaCapabilities() EvidenceSchemaCapabilities {
	return EvidenceSchemaCapabilities{Workflow: true, Automation: true, Lifecycle: true, ReleaseCoordination: true}
}

func EnsureEvidenceSchema(ctx context.Context, s Store) error {
	return EnsureEvidenceSchemaFor(ctx, s, FullEvidenceSchemaCapabilities())
}

func EnsureEvidenceSchemaFor(ctx context.Context, s Store, capabilities EvidenceSchemaCapabilities) error {
	text := s.ApplicationSchemaIDColumnType()
	indexText := s.RuntimeProfile().TextKeyColumnType(191)
	timestampNumber := "BIGINT"
	automationWorkspaceText := s.RuntimeProfile().TextKeyColumnType(128)
	automationKindText := s.RuntimeProfile().TextKeyColumnType(32)
	automationDefinitionText := s.RuntimeProfile().TextKeyColumnType(128)
	automationStatusText := s.RuntimeProfile().TextKeyColumnType(64)
	types := s.RuntimeProfile().EvidenceSchemaTypes(text)
	idempotencyScopeText := types.IdempotencyScope
	tables := map[string][]string{
		"_release_cohorts": {
			physicalAutoIncrementID(s.Driver()),
			"cohort_key " + text + " NOT NULL",
			"combination_sha256 " + indexText + " NOT NULL DEFAULT ''",
			"identity_json TEXT NOT NULL DEFAULT ''",
			"generation BIGINT NOT NULL DEFAULT 0",
			"revision BIGINT NOT NULL DEFAULT 0",
			"updated_at BIGINT NOT NULL DEFAULT 0",
		},
		"_release_instances": {
			physicalAutoIncrementID(s.Driver()),
			"instance_id " + text + " NOT NULL",
			"combination_sha256 " + indexText + " NOT NULL",
			"generation BIGINT NOT NULL",
			"lease_expires_at " + timestampNumber + " NOT NULL",
			"joined_at BIGINT NOT NULL",
			"heartbeat_at BIGINT NOT NULL",
		},
		WorkflowExecutionsTable: {
			physicalAutoIncrementID(s.Driver()),
			"workspace_id " + idempotencyScopeText + " NOT NULL",
			"execution_id " + text + " NOT NULL",
			"operation_id " + text + " NOT NULL DEFAULT ''",
			"workflow_key " + text + " NOT NULL",
			"name TEXT NOT NULL",
			"trigger " + text + " NOT NULL",
			"status " + indexText + " NOT NULL",
			"action_type " + text,
			"action_json TEXT NOT NULL",
			"payload_json TEXT NOT NULL",
			"result_json TEXT NOT NULL",
			"process_id " + indexText,
			"node_id " + indexText,
			"object_key " + text,
			"record_id " + text,
			"actor_id " + text,
			"run_as " + text,
			"idempotency_key " + text,
			"attempt INTEGER NOT NULL DEFAULT 0",
			"max_attempts INTEGER NOT NULL DEFAULT 0",
			"next_run_at BIGINT NOT NULL DEFAULT 0",
			"last_error TEXT",
			"lease_owner " + text + " NOT NULL DEFAULT ''",
			"lease_expires_at BIGINT NOT NULL DEFAULT 0",
			"fencing_token BIGINT NOT NULL DEFAULT 0",
			"message TEXT",
			"created_at BIGINT NOT NULL",
			"updated_at BIGINT NOT NULL",
		},
		"_action_assurance_grants": {
			physicalAutoIncrementID(s.Driver()),
			"grant_id " + text + " NOT NULL",
			"token_hash " + text + " NOT NULL",
			"workspace_id " + idempotencyScopeText + " NOT NULL",
			"user_id " + idempotencyScopeText + " NOT NULL",
			"action_key " + idempotencyScopeText + " NOT NULL",
			"object_key " + idempotencyScopeText + " NOT NULL",
			"record_id " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"payload_digest " + text + " NOT NULL",
			"methods_json TEXT NOT NULL",
			"approval_version " + text + " NOT NULL DEFAULT ''",
			"approval_hash " + text + " NOT NULL DEFAULT ''",
			"issued_at BIGINT NOT NULL",
			"expires_at BIGINT NOT NULL",
			"consumed_at BIGINT NOT NULL DEFAULT 0",
		},
		"_automation_runs": {
			physicalAutoIncrementID(s.Driver()),
			"run_id " + text + " NOT NULL",
			"workspace_id " + automationWorkspaceText + " NOT NULL",
			"run_kind " + automationKindText + " NOT NULL",
			"idempotency_key " + indexText + " NOT NULL",
			"rule_key " + automationDefinitionText + " NOT NULL",
			"object_key " + automationDefinitionText + " NOT NULL",
			"record_id " + indexText + " NOT NULL DEFAULT ''",
			"record_version " + text + " NOT NULL DEFAULT ''",
			"phase " + text + " NOT NULL DEFAULT ''",
			"operation " + text + " NOT NULL",
			"instruction_key " + text + " NOT NULL DEFAULT ''",
			"status " + automationStatusText + " NOT NULL",
			"actor_id " + text + " NOT NULL DEFAULT ''",
			"role_key " + text + " NOT NULL DEFAULT ''",
			"request_id " + text + " NOT NULL DEFAULT ''",
			"correlation_id " + text + " NOT NULL DEFAULT ''",
			"event_id " + text + " NOT NULL DEFAULT ''",
			"duration_ms INTEGER NOT NULL DEFAULT 0",
			"error_code " + text + " NOT NULL DEFAULT ''",
			"candidate_json TEXT NOT NULL DEFAULT '{}'",
			"trace_json TEXT NOT NULL DEFAULT '{}'",
			"result_json TEXT NOT NULL DEFAULT '{}'",
			"lease_owner " + text + " NOT NULL DEFAULT ''",
			"lease_expires_at BIGINT NOT NULL DEFAULT 0",
			"fencing_token BIGINT NOT NULL DEFAULT 1",
			"created_at BIGINT NOT NULL",
			"updated_at BIGINT NOT NULL",
		},
		"_publication_outbox": {
			physicalAutoIncrementID(s.Driver()),
			"message_id " + text + " NOT NULL",
			"trace_execution_id " + text + " NOT NULL DEFAULT ''",
			"publication_type " + idempotencyScopeText + " NOT NULL DEFAULT 'integration.connector'",
			"workspace_id " + idempotencyScopeText + " NOT NULL",
			"operation_id " + text + " NOT NULL DEFAULT ''",
			"application_key " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"source_event_id " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"event_type " + text + " NOT NULL DEFAULT ''",
			"intent_json TEXT NOT NULL DEFAULT '{}'",
			"connector_key " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"connection_key " + idempotencyScopeText,
			"operation " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"status " + indexText + " NOT NULL",
			"payload_json TEXT NOT NULL DEFAULT '{}'",
			"event_id " + text,
			"request_ref TEXT",
			"dedup_key " + idempotencyScopeText + " NOT NULL DEFAULT ''",
			"request_fingerprint " + text + " NOT NULL DEFAULT ''",
			"response_ref TEXT",
			"error TEXT",
			"attempt_count INTEGER NOT NULL DEFAULT 0",
			"next_attempt_at BIGINT NOT NULL DEFAULT 0",
			"last_attempt_at BIGINT NOT NULL DEFAULT 0",
			"lease_owner " + text + " NOT NULL DEFAULT ''",
			"lease_expires_at BIGINT NOT NULL DEFAULT 0",
			"fencing_token BIGINT NOT NULL DEFAULT 0",
			"remote_event_id " + text + " NOT NULL DEFAULT ''",
			"last_error_code " + text + " NOT NULL DEFAULT ''",
			"last_error TEXT NOT NULL DEFAULT ''",
			"terminal_at BIGINT NOT NULL DEFAULT 0",
			"created_by " + text + " NOT NULL DEFAULT ''",
			"created_at BIGINT NOT NULL",
			"updated_at BIGINT NOT NULL",
		},
	}
	if !capabilities.Workflow {
		delete(tables, WorkflowExecutionsTable)
	}
	if !capabilities.Automation {
		delete(tables, "_automation_runs")
	}
	if !capabilities.ReleaseCoordination {
		delete(tables, "_release_cohorts")
		delete(tables, "_release_instances")
	}
	return ensureEvidenceTables(ctx, s, tables)
}
