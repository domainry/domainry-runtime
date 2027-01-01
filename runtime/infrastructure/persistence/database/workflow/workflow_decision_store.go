package workflow

import (
	"context"
	"database/sql"
	"fmt"

	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowcontract "github.com/domainry/domainry-runtime/runtime/domain/workflow/contract"

	"strings"

	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"

	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/timevalue"

	"github.com/domainry/domainry-orm/query"
	notificationpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/notification"
	recordpersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/record"
)

type WorkflowDecisionStore struct {
	store *database.RuntimeStore
	db    workflowDatabase
}

func NewWorkflowDecisionStore(store *database.RuntimeStore) WorkflowDecisionStore {
	return WorkflowDecisionStore{store: store}
}

func (r WorkflowDecisionStore) database() workflowDatabase {
	if r.db != nil {
		return r.db
	}
	return r.store.DB()
}

func (r WorkflowDecisionStore) CommitWorkflowDecision(ctx context.Context, commit transactionmodel.WorkflowDecisionCommit) (committed bool, err error) {
	defer func() {
		if err != nil && commit.ExpectedProcessUpdatedAt != "" {
			err = r.approvalSnapshotError(err)
		}
	}()
	tenantID, err := requireWorkflowTenantID(commit.TenantID)
	if err != nil {
		return false, err
	}
	commit.TenantID = tenantID
	tx, err := r.database().BeginTx(ctx, recordMutationTxOptions())
	if err != nil {
		return false, fmt.Errorf("begin workflow decision: %w", err)
	}
	defer tx.Rollback()
	if err := r.guardApprovalSnapshotTx(ctx, tx, commit); err != nil {
		return false, err
	}
	decided, err := r.decideTaskTx(ctx, tx, commit)
	if err != nil || !decided {
		return decided, err
	}
	if err := recordpersistence.NewRecordStore(r.store).ApplyRecordMutationBatchTx(ctx, tx, commit.TenantID, commit.RecordMutations); err != nil {
		return false, err
	}
	for _, node := range commit.InsertNodes {
		node.TenantID = tenantID
		if err := r.insertNodeTx(ctx, tx, node); err != nil {
			return false, err
		}
	}
	for _, node := range commit.UpdateNodes {
		node.TenantID = tenantID
		if err := r.updateNodeTx(ctx, tx, node); err != nil {
			return false, err
		}
	}
	for _, task := range commit.InsertTasks {
		task.TenantID = tenantID
		if err := r.insertTaskTx(ctx, tx, task); err != nil {
			return false, err
		}
	}
	for _, task := range commit.UpdateTasks {
		task.TenantID = tenantID
		if task.TaskID == commit.DecidedTask.TaskID {
			continue
		}
		if err := r.updateTaskTx(ctx, tx, task); err != nil {
			return false, err
		}
	}
	for _, step := range commit.UpdateRouteSteps {
		step.TenantID = tenantID
		updated, err := updateWorkflowRouteStepTx(ctx, r.store, tx, step, workflowRouteStepExpectedStatus(step))
		if err != nil {
			return false, err
		}
		// The route rows are the electorate authority. A step that already left
		// the status this decision computed from was configured or activated by
		// a competing decision, so the whole decision must be recomputed.
		if !updated {
			return false, workflowcontract.ErrWorkflowDecisionSnapshotChanged
		}
	}
	if commit.Process != nil {
		commit.Process.TenantID = tenantID
		if err := r.updateProcessTx(ctx, tx, *commit.Process); err != nil {
			return false, err
		}
	}
	for _, event := range commit.Events {
		event.TenantID = tenantID
		if err := r.insertEventTx(ctx, tx, event); err != nil {
			return false, err
		}
	}
	for _, execution := range commit.InsertExecutions {
		execution.TenantID = tenantID
		if err := r.insertExecutionTx(ctx, tx, execution); err != nil {
			return false, err
		}
		if err := RegisterWorkflowContinuationScope(ctx, r.store, tx, tenantID, execution.UpdatedAt); err != nil {
			return false, err
		}
	}
	for _, event := range commit.NotificationEvents {
		event.TenantID = tenantID
		if err := notificationpersistence.NewInboxEventWriter(r.store).InsertEventTx(ctx, tx, event); err != nil {
			return false, err
		}
	}
	if commit.WorkflowExecution != nil {
		commit.WorkflowExecution.TenantID = tenantID
		if err := r.updateExecutionTx(ctx, tx, *commit.WorkflowExecution); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit workflow decision: %w", err)
	}
	records := recordpersistence.NewRecordStore(r.store)
	records.PublishCommittedOutboxWakeups(ctx, tenantID, commit.RecordMutations)
	// Workflow decisions already wake the in-process continuation service from
	// the workflow application dependency. Publishing the same locators through
	// the record worker broker here races that wake and can run one continuation
	// twice while its action idempotency lease is still active.
	records.PublishCommittedNotificationWakeups(ctx, tenantID, commit.RecordMutations)
	records.PublishCommittedRecordTimerWakeups(tenantID, commit.RecordMutations)
	notifications := notificationpersistence.NewInboxEventWriter(r.store)
	for _, event := range commit.NotificationEvents {
		event.TenantID = tenantID
		notifications.PublishCommittedEventWakeup(event)
	}
	return true, nil
}

func (r WorkflowDecisionStore) CommitWorkflowState(ctx context.Context, commit transactionmodel.WorkflowStateCommit) error {
	tenantID, err := requireWorkflowTenantID(commit.TenantID)
	if err != nil {
		return err
	}
	tx, err := r.database().BeginTx(ctx, recordMutationTxOptions())
	if err != nil {
		return fmt.Errorf("begin workflow state commit: %w", err)
	}
	defer tx.Rollback()
	if expected := commit.ExpectedWaitingRevision; expected != "" {
		p := commit.Process
		if p == nil || p.TenantID != tenantID || p.Status != "running" {
			return fmt.Errorf("invalid workflow wait target")
		}
		if p.ProcessID == "" || p.UpdatedAt == "" || timevalue.Millis(p.UpdatedAt) <= timevalue.Millis(expected) {
			return fmt.Errorf("invalid workflow wait claim")
		}
		if err := r.claimWaitingRevision(ctx, tx, tenantID, p.ProcessID, expected, p.UpdatedAt); err != nil {
			return err
		}
	}
	for _, node := range commit.InsertNodes {
		node.TenantID = tenantID
		if err := r.insertNodeTx(ctx, tx, node); err != nil {
			return err
		}
	}
	for _, node := range commit.UpdateNodes {
		node.TenantID = tenantID
		if err := r.updateNodeTx(ctx, tx, node); err != nil {
			return err
		}
	}
	for _, task := range commit.UpdateTasks {
		task.TenantID = tenantID
		if err := r.updateTaskTx(ctx, tx, task); err != nil {
			return err
		}
	}
	if commit.Process != nil {
		commit.Process.TenantID = tenantID
		if err := r.updateProcessTx(ctx, tx, *commit.Process); err != nil {
			return err
		}
	}
	for _, event := range commit.Events {
		event.TenantID = tenantID
		if err := r.insertEventTx(ctx, tx, event); err != nil {
			return err
		}
	}
	if commit.WorkflowExecution != nil {
		commit.WorkflowExecution.TenantID = tenantID
		if err := r.updateExecutionTx(ctx, tx, *commit.WorkflowExecution); err != nil {
			return err
		}
	}
	for _, execution := range commit.InsertExecutions {
		execution.TenantID = tenantID
		if err := r.insertExecutionTx(ctx, tx, execution); err != nil {
			return err
		}
		if err := RegisterWorkflowContinuationScope(ctx, r.store, tx, tenantID, execution.UpdatedAt); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit workflow state: %w", err)
	}
	return nil
}

func recordMutationTxOptions() *sql.TxOptions {
	return &sql.TxOptions{Isolation: sql.LevelSerializable}
}

func stringsJoinIdentifiers(store *database.RuntimeStore, columns ...string) string {
	values := make([]string, 0, len(columns))
	for _, column := range columns {
		values = append(values, store.Identifier(column))
	}
	return strings.Join(values, ", ")
}

func stringsJoinPlaceholders(store *database.RuntimeStore, count int) string {
	values := make([]string, 0, count)
	for position := 1; position <= count; position++ {
		values = append(values, store.Placeholder(position))
	}
	return strings.Join(values, ", ")
}

func (r WorkflowDecisionStore) insertExecutionTx(ctx context.Context, tx *sql.Tx, execution workflowmodel.WorkflowExecution) error {
	columns, values, err := workflowExecutionInsertValues(execution)
	if err != nil {
		return err
	}
	return r.insertTx(ctx, tx, "_workflow_executions", columns, values)
}

func (r WorkflowDecisionStore) decideTaskTx(ctx context.Context, tx *sql.Tx, commit transactionmodel.WorkflowDecisionCommit) (bool, error) {
	task := commit.DecidedTask
	status := strings.TrimSpace(commit.ExpectedTaskStatus)
	if status == "" {
		status = "open"
	}
	queryValue, args, err := query.NewTenantUpdateBuilder(r.store.SQLRenderer, "_workflow_tasks", commit.TenantID).
		Set("status", task.Status).Set("decision", task.Decision).Set("comment", task.Comment).Set("completed_by", task.CompletedBy).
		Set("completed_at", timevalue.Millis(task.CompletedAt)).Set("updated_at", timevalue.Millis(task.UpdatedAt)).
		Where(query.And(query.Equal("task_id", task.TaskID), query.Equal("assignee_user_id", commit.ExpectedAssigneeID), query.Equal("status", status))).Build()
	if err != nil {
		return false, fmt.Errorf("build workflow task decision: %w", err)
	}
	result, err := tx.ExecContext(ctx, queryValue, args...)
	if err != nil {
		return false, fmt.Errorf("decide workflow task: %w", err)
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

func (r WorkflowDecisionStore) insertNodeTx(ctx context.Context, tx *sql.Tx, node workflowmodel.WorkflowNodeInstance) error {
	input, _ := database.MarshalTimeJSON(database.NonNilMap(node.Input))
	output, _ := database.MarshalTimeJSON(database.NonNilMap(node.Output))
	columns := workflowNodeColumns
	values := []any{node.TenantID, node.NodeInstanceID, node.ProcessID, node.NodeID, node.NodeType, node.Iteration, node.Status, string(input), string(output), node.ErrorCode, timevalue.Millis(node.StartedAt), timevalue.Millis(node.CompletedAt)}
	return r.insertTx(ctx, tx, "_workflow_node_instances", columns, values)
}

func (r WorkflowDecisionStore) updateNodeTx(ctx context.Context, tx *sql.Tx, node workflowmodel.WorkflowNodeInstance) error {
	input, _ := database.MarshalTimeJSON(database.NonNilMap(node.Input))
	output, _ := database.MarshalTimeJSON(database.NonNilMap(node.Output))
	return r.updateTx(ctx, tx, "_workflow_node_instances", node.TenantID, node.NodeInstanceID, []string{"status", "input_json", "output_json", "error_code", "completed_at"}, []any{node.Status, string(input), string(output), node.ErrorCode, timevalue.Millis(node.CompletedAt)})
}

func (r WorkflowDecisionStore) insertTaskTx(ctx context.Context, tx *sql.Tx, task workflowmodel.WorkflowTask) error {
	evidence, _ := database.MarshalTimeJSON(task.AssigneeEvidence)
	resolver, _ := database.MarshalTimeJSON(task.ResolverSnapshot)
	columns := workflowTaskColumns()
	values := []any{task.TenantID, task.TaskID, task.ProcessID, task.NodeInstanceID, task.NodeID, task.Title, task.AssigneeUserID, task.AssigneeName, task.AssigneeRoleKey, task.AssigneeResolverKey, string(evidence), string(resolver), task.CandidateSource, task.NodeDefinitionVersion, task.Sequence, task.Status, task.Decision, task.Comment, timevalue.Millis(task.DueAt), task.CompletedBy, timevalue.Millis(task.CompletedAt), timevalue.Millis(task.CreatedAt), timevalue.Millis(task.UpdatedAt)}
	return r.insertTx(ctx, tx, "_workflow_tasks", columns, values)
}

func (r WorkflowDecisionStore) updateTaskTx(ctx context.Context, tx *sql.Tx, task workflowmodel.WorkflowTask) error {
	evidence, _ := database.MarshalTimeJSON(task.AssigneeEvidence)
	columns := []string{"assignee_user_id", "assignee_name", "assignee_role_key", "assignee_resolver_key", "assignee_evidence_json", "status", "decision", "comment", "due_at", "completed_by", "completed_at", "updated_at"}
	values := []any{task.AssigneeUserID, task.AssigneeName, task.AssigneeRoleKey, task.AssigneeResolverKey, string(evidence), task.Status, task.Decision, task.Comment, timevalue.Millis(task.DueAt), task.CompletedBy, timevalue.Millis(task.CompletedAt), timevalue.Millis(task.UpdatedAt)}
	return r.updateTx(ctx, tx, "_workflow_tasks", task.TenantID, task.TaskID, columns, values)
}

func (r WorkflowDecisionStore) updateProcessTx(ctx context.Context, tx *sql.Tx, process workflowmodel.WorkflowProcessInstance) error {
	definition, _ := database.MarshalTimeJSON(process.DefinitionSnapshot)
	currentNodes, _ := database.MarshalTimeJSON(process.CurrentNodeIDs)
	variables, _ := database.MarshalTimeJSON(database.NonNilMap(process.Variables))
	result, _ := database.MarshalTimeJSON(database.NonNilMap(process.Result))
	columns := []string{"operation_id", "workflow_key", "workflow_name", "workflow_definition_version_id", "definition_version", "definition_hash", "definition_json", "object_key", "record_id", "initiator_id", "initiator_role_key", "status", "current_node_ids_json", "variables_json", "result_json", "error_code", "created_at", "updated_at", "completed_at"}
	values := []any{process.OperationID, process.WorkflowKey, process.WorkflowName, process.DefinitionVersionID, process.DefinitionVersion, process.DefinitionHash, string(definition), process.ObjectKey, process.RecordID, process.InitiatorID, process.InitiatorRoleKey, process.Status, string(currentNodes), string(variables), string(result), process.ErrorCode, timevalue.Millis(process.CreatedAt), timevalue.Millis(process.UpdatedAt), timevalue.Millis(process.CompletedAt)}
	return r.updateTx(ctx, tx, "_workflow_process_instances", process.TenantID, process.ProcessID, columns, values)
}

func (r WorkflowDecisionStore) insertEventTx(ctx context.Context, tx *sql.Tx, event workflowmodel.WorkflowProcessEvent) error {
	metadata, _ := database.MarshalTimeJSON(database.NonNilMap(event.Metadata))
	return r.insertTx(ctx, tx, "_workflow_process_events", workflowEventColumns, []any{event.TenantID, event.EventID, event.ProcessID, event.NodeID, event.TaskID, event.Event, event.ActorID, event.Summary, string(metadata), timevalue.Millis(event.CreatedAt)})
}

func (r WorkflowDecisionStore) updateExecutionTx(ctx context.Context, tx *sql.Tx, execution workflowmodel.WorkflowExecution) error {
	columns := workflowExecutionMutableColumns()
	values, err := workflowExecutionMutableValues(execution)
	if err != nil {
		return err
	}
	return r.updateTx(ctx, tx, "_workflow_executions", execution.TenantID, execution.ExecutionID, columns, values)
}

func (r WorkflowDecisionStore) insertTx(ctx context.Context, tx *sql.Tx, table string, columns []string, values []any) error {
	tenantID, scopedColumns, scopedValues, err := workflowScopedInsert(columns, values)
	if err != nil {
		return err
	}
	if err := r.store.GuardSubjectEvidenceWrite(ctx, tx, tenantID, table, columns, values); err != nil {
		return err
	}
	queryValue, args, err := query.NewTenantInsertBuilder(r.store.SQLRenderer, table, tenantID).Columns(scopedColumns...).Values(scopedValues...).Build()
	if err != nil {
		return fmt.Errorf("build %s insert: %w", table, err)
	}
	_, err = tx.ExecContext(ctx, queryValue, args...)
	return err
}

func (r WorkflowDecisionStore) updateTx(ctx context.Context, tx *sql.Tx, table, tenantID, id string, columns []string, values []any) error {
	if len(columns) != len(values) {
		return fmt.Errorf("build %s update: columns=%d values=%d", table, len(columns), len(values))
	}
	builder := query.NewTenantUpdateBuilder(r.store.SQLRenderer, table, tenantID)
	for index, column := range columns {
		builder.Set(column, values[index])
	}
	predicates := []query.Predicate{query.Equal(workflowEntityIDColumn(table), id), r.store.SubjectEvidenceWriteAllowed(tenantID, table, id)}
	for i, column := range columns {
		if column == "status" && values[i] != "cancelled" {
			predicates = append(predicates, query.NotEqual("status", "cancelled"))
		}
	}
	queryValue, args, err := builder.Where(query.And(predicates...)).Build()
	if err != nil {
		return fmt.Errorf("build %s update: %w", table, err)
	}
	result, err := tx.ExecContext(ctx, queryValue, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

func workflowScopedInsert(columns []string, values []any) (string, []string, []any, error) {
	if len(columns) != len(values) {
		return "", nil, nil, fmt.Errorf("workflow insert columns=%d values=%d", len(columns), len(values))
	}
	tenantID := ""
	scopedColumns := make([]string, 0, len(columns)-1)
	scopedValues := make([]any, 0, len(values)-1)
	for index, column := range columns {
		if column == "tenant_id" {
			tenantID = strings.TrimSpace(fmt.Sprint(values[index]))
			continue
		}
		scopedColumns = append(scopedColumns, column)
		scopedValues = append(scopedValues, values[index])
	}
	if _, err := requireWorkflowTenantID(tenantID); err != nil {
		return "", nil, nil, err
	}
	return tenantID, scopedColumns, scopedValues, nil
}
