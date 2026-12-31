package automation

import (
	"context"
	"strings"
	"time"

	apperror "github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/entityid"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	connectormodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
	automationcontract "github.com/domainry/domainry-runtime/runtime/domain/automation/contract"
	automationmodel "github.com/domainry/domainry-runtime/runtime/domain/automation/model"
	automationprojection "github.com/domainry/domainry-runtime/runtime/domain/automation/projection"
	automationrepository "github.com/domainry/domainry-runtime/runtime/domain/automation/repository"
	automationruntime "github.com/domainry/domainry-runtime/runtime/domain/automation/runtime"
	automationbusiness "github.com/domainry/domainry-runtime/runtime/domain/automation/service"
	capability "github.com/domainry/domainry-runtime/runtime/domain/capability/contract"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	publicationmodel "github.com/domainry/domainry-runtime/runtime/domain/publication/model"
	publicationrepository "github.com/domainry/domainry-runtime/runtime/domain/publication/repository"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordrepository "github.com/domainry/domainry-runtime/runtime/domain/record/repository"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

type AutomationConnectorCatalog interface {
	Schema() connectormodel.IntegrationSchema
}

type AutomationWorkflowRunner interface {
	RunAutomationWorkflow(context.Context, string, map[string]any, principalmodel.Principal) (workflowmodel.WorkflowRunResult, error)
}

type AutomationApplicationDependencies struct {
	Object                func(string) definitionmodel.ObjectSchema
	Rules                 automationcontract.AutomationRuleRegistry
	Definitions           automationcontract.AutomationRuleDefinitionStore
	Connectors            AutomationConnectorCatalog
	RecordRepository      recordrepository.RecordRepository
	WorkerStore           automationcontract.AutomationWorkerStore
	ExecutionRepository   automationrepository.AutomationExecutionRepository
	DeliveryRepository    publicationrepository.Repository
	IntegrationManagement integrationsdk.Management
	IntegrationOperations integrationsdk.Operations
	Audit                 func(context.Context, string, string, string, principalmodel.Principal, string, map[string]any, map[string]any, map[string]any)
	Principal             func(context.Context, string, string, string) principalmodel.Principal
	Schema                func(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot
	InvokeAction          func(context.Context, actionmodel.ActionInvocation) (actionmodel.ActionInvocationResult, error)
	Workflows             AutomationWorkflowRunner
	CanAccess             func(principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) bool
	MutationScope         func(principalmodel.Principal, definitionmodel.ObjectSchema, string) (*recordmodel.RecordScopeExpression, error)
	ValidateRule          func(context.Context, automationmodel.AutomationRuleSchema) error
	Worker                workerplatform.Dependencies
	NotificationCompiler  func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	NotificationCommitter AutomationExecutionNotificationCommitter
}

type AutomationExecutionNotificationCommitter interface {
	CommitAutomationExecution(context.Context, automationmodel.AutomationRuleExecution) error
	CommitAutomationExecutionNotification(context.Context, automationmodel.AutomationRuleExecution, notificationmodel.NotificationEvent) error
}

// AutomationApplicationService coordinates Automation use cases with explicit
// cross-owner Runtime ports and Metadata persistence seams. Automation rules,
// history, execution catalog, validation, simulation and dispatch policy remain in
// domain/automation.
type AutomationApplicationService struct {
	object              func(string) definitionmodel.ObjectSchema
	rules               automationcontract.AutomationRuleRegistry
	connectors          AutomationConnectorCatalog
	recordRepo          recordrepository.RecordRepository
	workerRepo          automationcontract.AutomationWorkerStore
	executionRepo       automationrepository.AutomationExecutionRepository
	deliveryRepo        publicationrepository.Repository
	audit               func(context.Context, string, string, string, principalmodel.Principal, string, map[string]any, map[string]any, map[string]any)
	principal           func(context.Context, string, string, string) principalmodel.Principal
	schema              func(context.Context, principalmodel.Principal) appschemamodel.ApplicationSchemaSnapshot
	invokeAction        func(context.Context, actionmodel.ActionInvocation) (actionmodel.ActionInvocationResult, error)
	workflows           AutomationWorkflowRunner
	canAccess           func(principalmodel.Principal, definitionmodel.ObjectSchema, recordmodel.Record) bool
	mutationScope       func(principalmodel.Principal, definitionmodel.ObjectSchema, string) (*recordmodel.RecordScopeExpression, error)
	validateRule        func(context.Context, automationmodel.AutomationRuleSchema) error
	management          *AutomationManagementApplicationService
	worker              workerplatform.Dependencies
	compileNotification func(notificationmodel.NotificationIntent) (notificationmodel.NotificationEvent, error)
	commitNotification  AutomationExecutionNotificationCommitter
}

func NewAutomationApplicationService(dependencies AutomationApplicationDependencies) *AutomationApplicationService {
	if dependencies.Object == nil {
		dependencies.Object = func(key string) definitionmodel.ObjectSchema { return definitionmodel.ObjectSchema{Key: key} }
	}
	dependencies.Worker = workerplatform.NormalizeDependencies(dependencies.Worker)
	service := &AutomationApplicationService{
		object: dependencies.Object, rules: dependencies.Rules, connectors: dependencies.Connectors,
		recordRepo: dependencies.RecordRepository, workerRepo: dependencies.WorkerStore, executionRepo: dependencies.ExecutionRepository,
		deliveryRepo: dependencies.DeliveryRepository,
		audit:        dependencies.Audit, principal: dependencies.Principal, schema: dependencies.Schema,
		invokeAction: dependencies.InvokeAction, workflows: dependencies.Workflows,
		canAccess: dependencies.CanAccess, mutationScope: dependencies.MutationScope, validateRule: dependencies.ValidateRule,
		worker: dependencies.Worker, compileNotification: dependencies.NotificationCompiler, commitNotification: dependencies.NotificationCommitter,
	}
	service.management = NewAutomationManagementApplicationService(AutomationManagementDependencies{
		Rules: service.rules, Definitions: dependencies.Definitions, Executions: service.executionRepo,
		ListInvocations: func(ctx context.Context, tenantID string, filter automationmodel.AutomationExecutionFilter) ([]integrationsdk.Invocation, error) {
			// Provider invocation evidence is owned by Integration and is not
			// mirrored into Runtime automation state.
			if dependencies.IntegrationOperations == nil {
				return []integrationsdk.Invocation{}, nil
			}
			return dependencies.IntegrationOperations.ListInvocations(ctx, integrationsdk.InvocationQuery{
				TenantID: tenantID, ConnectorKey: filter.ConnectorKey,
				Status: filter.Status, Limit: filter.Limit,
			})
		},
		ListOutbox: func(ctx context.Context, tenantID string) ([]publicationmodel.Message, error) {
			if service.deliveryRepo == nil {
				return []publicationmodel.Message{}, nil
			}
			return service.deliveryRepo.ListOutbox(ctx, tenantID, "__automation__", "", 500)
		},
		ListConnections: func(ctx context.Context, tenantID string) ([]integrationsdk.Connection, error) {
			if dependencies.IntegrationManagement == nil {
				return []integrationsdk.Connection{}, nil
			}
			return dependencies.IntegrationManagement.ListConnections(ctx, tenantID)
		},
		Connectors: func(ctx context.Context, principal principalmodel.Principal) []connectormodel.ConnectorSchema {
			return service.schema(ctx, principal).Integrations.Connectors
		},
		ValidateDefinition: service.validateRule,
		ExecuteRule: func(ctx context.Context, rule automationmodel.AutomationRuleSchema, phase string, input, before, candidate map[string]any, record *recordmodel.Record, principal principalmodel.Principal) (automationprojection.AutomationRuleTrace, error) {
			return service.executeRule(ctx, rule, phase, "", input, before, candidate, record, principal)
		},
		Audit: service.audit,
	})
	return service
}

func (s *AutomationApplicationService) ValidateIntegrationOutput(action automationmodel.AutomationInstructionSchema, output map[string]any) error {
	return automationbusiness.ValidateIntegrationOutput(s.connectors.Schema().Connectors, action, output)
}

func (s *AutomationApplicationService) RunBefore(ctx context.Context, objectKey, operation, recordID string, input, before, candidate map[string]any, principal principalmodel.Principal) ([]automationprojection.AutomationRuleTrace, error) {
	if err := automationAuthorizeCommand(principal); err != nil {
		return nil, err
	}
	rules, err := s.management.EffectiveRules(ctx, automationTenantID(principal))
	if err != nil {
		return nil, managementError(apperror.KindInternal, "backend.automation.definition_read_failed", err)
	}
	traces, err := NewAutomationBeforeApplicationService(BeforeServiceDependencies{
		Object: s.object,
		Rules:  automationRuleSliceRegistry{rules: rules},
		ExecuteRule: func(execCtx context.Context, rule automationmodel.AutomationRuleSchema, input, before, candidate map[string]any, recordID string, principal principalmodel.Principal) (automationprojection.AutomationRuleTrace, error) {
			started := time.Now()
			trace, executeErr := executeBeforeRule(execCtx, rule, input, before, candidate, principal)
			runID, idErr := entityid.New("autorun")
			if idErr != nil {
				return automationprojection.AutomationRuleTrace{}, managementError(apperror.KindInternal, "backend.internal", idErr)
			}
			trace.ExecutionID = runID
			trace.DurationMS = time.Since(started).Milliseconds()
			if s.executionRepo != nil {
				_, _ = s.executionRepo.InsertExecution(execCtx, automationTenantID(principal), automationmodel.AutomationRuleExecution{
					RunID:      trace.ExecutionID,
					TenantID:   automationTenantID(principal),
					RuleKey:    rule.Key,
					ObjectKey:  rule.ObjectKey,
					RecordID:   recordID,
					Phase:      "before",
					Operation:  rule.Trigger.Operation,
					Status:     trace.Status,
					ActorID:    principal.UserID,
					RoleKey:    principal.RoleKey,
					RequestID:  principal.RequestID,
					DurationMS: trace.DurationMS,
					ErrorCode:  trace.ErrorCode,
					Candidate:  recordvalidation.RecordCloneData(candidate),
					Trace:      automationbusiness.TraceMap(trace),
				})
			}
			return trace, executeErr
		},
	}).Run(ctx, objectKey, operation, recordID, input, before, candidate, principal)
	return traces, err
}

func (s *AutomationApplicationService) matchingRules(objectKey, phase, operation string, before, candidate map[string]any) []automationmodel.AutomationRuleSchema {
	return automationbusiness.MatchingRules(s.rules.List(), s.object(objectKey), phase, operation, before, candidate)
}

func (s *AutomationApplicationService) FindBeforeCreateReplay(ctx context.Context, object definitionmodel.ObjectSchema, input map[string]any, principal principalmodel.Principal) (recordmodel.Record, bool, error) {
	if err := automationAuthorizeQuery(principal); err != nil {
		return recordmodel.Record{}, false, err
	}
	rules, err := s.management.EffectiveRules(ctx, automationTenantID(principal))
	if err != nil {
		return recordmodel.Record{}, false, managementError(apperror.KindInternal, "backend.automation.definition_read_failed", err)
	}
	return AutomationFindBeforeCreateReplay(ctx, rules, s.recordRepo, object, input, principal, s.mutationScope, s.canAccess)
}

func (s *AutomationApplicationService) AfterOutbox(ctx context.Context, objectKey, operation string, before map[string]any, record recordmodel.Record, principal principalmodel.Principal) ([]publicationmodel.Message, error) {
	if automationAuthorizeCommand(principal) != nil {
		return nil, nil
	}
	rules, err := s.management.EffectiveRules(ctx, automationTenantID(principal))
	if err != nil {
		return nil, managementError(apperror.KindInternal, "backend.automation.definition_read_failed", err)
	}
	return AutomationAfterOutbox(rules, s.object(objectKey), operation, before, record, principal, automationTenantID(principal)), nil
}

// RunWebhookAutomation executes one Integration-verified event against the
// current Tenant publication of a finite rule. Integration owns webhook
// verification, raw payload durability and mapping; Automation receives only
// mapped input plus immutable source identities.
func (s *AutomationApplicationService) RunWebhookAutomation(ctx context.Context, request automationmodel.AutomationWebhookTriggerRequest, principal principalmodel.Principal) (automationprojection.AutomationRuleTrace, error) {
	if err := automationAuthorizeCommand(principal); err != nil {
		return automationprojection.AutomationRuleTrace{}, err
	}
	request.RuleKey = strings.TrimSpace(request.RuleKey)
	request.EventID = strings.TrimSpace(request.EventID)
	request.MappingKey = strings.TrimSpace(request.MappingKey)
	request.MappingRevision = strings.TrimSpace(request.MappingRevision)
	request.Provider = strings.TrimSpace(request.Provider)
	request.EventType = strings.TrimSpace(request.EventType)
	request.ExternalID = strings.TrimSpace(request.ExternalID)
	if request.RuleKey == "" || request.EventID == "" || request.MappingKey == "" || request.MappingRevision == "" || request.Provider == "" || request.EventType == "" || request.ExternalID == "" {
		return automationprojection.AutomationRuleTrace{}, automationError(apperror.KindBadRequest, "backend.automation.webhook_trigger_invalid", nil)
	}
	rule, found, err := s.management.EffectiveRule(ctx, automationTenantID(principal), request.RuleKey)
	if err != nil {
		return automationprojection.AutomationRuleTrace{}, managementError(apperror.KindInternal, "backend.automation.definition_read_failed", err)
	}
	if !found || !rule.Enabled || rule.Trigger.Phase != "webhook" || strings.TrimSpace(rule.Trigger.Source) != request.Provider || strings.TrimSpace(rule.Trigger.Operation) != request.EventType {
		return automationprojection.AutomationRuleTrace{}, automationError(apperror.KindBadRequest, "backend.automation.webhook_rule_not_found", nil, "rule", request.RuleKey)
	}
	principal.CausationID = request.EventID
	input := recordvalidation.RecordCloneData(request.Input)
	record := recordmodel.Record{RecordID: request.EventID, Data: recordvalidation.RecordCloneData(input)}
	automationruntime.AutomationBindRecordVersion(&record, request.EventID+":"+request.MappingRevision)
	return s.executeRule(ctx, rule, "webhook", request.EventID, input, nil, recordvalidation.RecordCloneData(input), &record, principal)
}

func (s *AutomationApplicationService) ExecuteBeforeRule(execCtx context.Context, rule automationmodel.AutomationRuleSchema, input, before, candidate map[string]any, principal principalmodel.Principal) (automationprojection.AutomationRuleTrace, error) {
	if err := automationAuthorizeCommand(principal); err != nil {
		return automationprojection.AutomationRuleTrace{}, err
	}
	return executeBeforeRule(execCtx, rule, input, before, candidate, principal)
}

func (s *AutomationApplicationService) executeRule(execCtx context.Context, rule automationmodel.AutomationRuleSchema, phase, eventID string, input, before, candidate map[string]any, record *recordmodel.Record, principal principalmodel.Principal) (automationprojection.AutomationRuleTrace, error) {
	return s.executeRuleWithPersistence(execCtx, rule, phase, eventID, input, before, candidate, record, principal, nil)
}

func (s *AutomationApplicationService) executeRuleWithPersistence(execCtx context.Context, rule automationmodel.AutomationRuleSchema, phase, eventID string, input, before, candidate map[string]any, record *recordmodel.Record, principal principalmodel.Principal, persist func(context.Context, automationmodel.AutomationRuleExecution) error) (automationprojection.AutomationRuleTrace, error) {
	if strings.TrimSpace(phase) == "before" {
		return executeBeforeRule(execCtx, rule, input, before, candidate, principal)
	}
	eventID = strings.TrimSpace(eventID)
	actionContext := automationmodel.AutomationRenderContext{}
	return NewAutomationRuleApplicationServiceWithWorker(s.executionRepo, s.workerRepo, s.audit, s.worker).Execute(execCtx, RuleExecutionRequest{
		Rule: rule, Phase: phase, EventID: eventID, Input: input, Before: before, Candidate: candidate, Record: record,
		Principal: principal, TenantID: automationTenantID(principal),
		Initialize: func() {
			actionContext = automationmodel.AutomationRenderContext{
				Payload: candidate,
				Record:  recordvalidation.RecordCloneData(candidate),
				Input:   recordvalidation.RecordCloneData(input),
				Before:  recordvalidation.RecordCloneData(before),
				Actor:   map[string]any{"user_id": principal.UserID, "role": principal.RoleKey},
				Event: map[string]any{
					"id":         eventID,
					"phase":      phase,
					"operation":  rule.Trigger.Operation,
					"object_key": rule.ObjectKey,
					"timestamp":  time.Now().UTC().UnixMilli(),
				},
				Results: map[string]automationmodel.AutomationInstructionResult{},
			}
			if record != nil {
				actionContext.Record = recordvalidation.RecordCloneData(record.Data)
				actionContext.Record["id"] = record.RecordID
				actionContext.Record["created_at"] = record.CreatedAt
				actionContext.Record["updated_at"] = record.UpdatedAt
			}
		},
		MatchCondition: func(clause automationmodel.AutomationConditionClause) bool {
			step := map[string]any{"source": clause.Reference, "operator": clause.Operator, "value": clause.Value}
			return automationruntime.AutomationAssert(step, &actionContext) == nil
		},
		ExecuteInstruction: func(instructionCtx context.Context, instruction automationmodel.AutomationInstructionSchema) (automationmodel.AutomationInstructionResult, error) {
			return s.executeInstruction(instructionCtx, rule, instruction, &actionContext, record, principal)
		},
		StoreResult: func(alias string, result automationmodel.AutomationInstructionResult) {
			actionContext.Results[alias] = result
		},
		PersistExecution: persist,
	})
}

func (s *AutomationApplicationService) AutomationExecutionCatalog(ctx context.Context, principal principalmodel.Principal) (capability.CapabilityAutomationCatalog, error) {
	return s.management.ExecutionCatalog(ctx, principal)
}

func (s *AutomationApplicationService) AutomationRules(ctx context.Context, principal principalmodel.Principal) ([]automationmodel.AutomationRuleSchema, error) {
	return s.management.Rules(ctx, principal)
}

func (s *AutomationApplicationService) AutomationExecutions(ctx context.Context, filter automationmodel.AutomationExecutionFilter, principal principalmodel.Principal) (automationprojection.AutomationExecutionHistory, error) {
	return s.management.ExecutionHistory(ctx, filter, principal)
}

func (s *AutomationApplicationService) AutomationRule(ctx context.Context, ruleKey string, principal principalmodel.Principal) (automationmodel.AutomationRuleSchema, error) {
	return s.management.Rule(ctx, ruleKey, principal)
}

func (s *AutomationApplicationService) SimulateAutomationRule(ctx context.Context, ruleKey string, request automationcontract.AutomationSimulationRequest, principal principalmodel.Principal) (automationprojection.AutomationSimulationResult, error) {
	if err := automationAuthorizeEndpoint(principal, "POST /automation/rules/{ruleKey}/simulate"); err != nil {
		return automationprojection.AutomationSimulationResult{}, err
	}
	rule, found, resolveErr := s.management.EffectiveRule(ctx, automationTenantID(principal), strings.TrimSpace(ruleKey))
	if resolveErr != nil {
		return automationprojection.AutomationSimulationResult{}, managementError(apperror.KindInternal, "backend.automation.definition_read_failed", resolveErr)
	}
	if !found {
		return automationprojection.AutomationSimulationResult{}, managementError(apperror.KindNotFound, "backend.automation.not_found", nil)
	}
	return s.management.SimulateRule(ctx, rule, request, principal)
}

func (s *AutomationApplicationService) AutomationManagedRules(ctx context.Context, principal principalmodel.Principal) ([]automationmodel.AutomationManagedRule, error) {
	return s.management.ManagedRules(ctx, principal)
}

func (s *AutomationApplicationService) SaveAutomationRuleDraft(ctx context.Context, ruleKey string, request automationmodel.AutomationSaveDraftRequest, principal principalmodel.Principal) (automationmodel.AutomationRuleDefinition, error) {
	return s.management.SaveDraft(ctx, ruleKey, request, principal)
}

func (s *AutomationApplicationService) PublishAutomationRuleDraft(ctx context.Context, ruleKey string, request automationmodel.AutomationPublishDraftRequest, principal principalmodel.Principal) (automationmodel.AutomationRuleDefinition, error) {
	return s.management.PublishDraft(ctx, ruleKey, request, principal)
}

func (s *AutomationApplicationService) SetAutomationRuleEnabled(ctx context.Context, ruleKey string, request automationmodel.AutomationSetEnabledRequest, principal principalmodel.Principal) (automationmodel.AutomationRuleDefinition, error) {
	return s.management.SetEnabled(ctx, ruleKey, request, principal)
}

func (s *AutomationApplicationService) DiscardAutomationRuleDraft(ctx context.Context, ruleKey string, request automationmodel.AutomationDiscardDraftRequest, principal principalmodel.Principal) (automationmodel.AutomationRuleDefinition, error) {
	return s.management.DiscardDraft(ctx, ruleKey, request, principal)
}

type automationRuleSliceRegistry struct {
	rules []automationmodel.AutomationRuleSchema
}

func (r automationRuleSliceRegistry) List() []automationmodel.AutomationRuleSchema {
	return append([]automationmodel.AutomationRuleSchema(nil), r.rules...)
}

func (r automationRuleSliceRegistry) Get(key string) (automationmodel.AutomationRuleSchema, bool) {
	for _, rule := range r.rules {
		if rule.Key == strings.TrimSpace(key) {
			return rule, true
		}
	}
	return automationmodel.AutomationRuleSchema{}, false
}

func (s *AutomationApplicationService) executeInstruction(execCtx context.Context, rule automationmodel.AutomationRuleSchema, instruction automationmodel.AutomationInstructionSchema, actionContext *automationmodel.AutomationRenderContext, record *recordmodel.Record, principal principalmodel.Principal) (automationmodel.AutomationInstructionResult, error) {
	return NewAutomationInstructionDispatchApplicationService(AutomationInstructionDispatchDependencies{
		InvokeAction: s.invokeAction,
		RunWorkflow: func(ctx context.Context, workflowKey string, payload map[string]any, principal principalmodel.Principal) (map[string]any, error) {
			run, err := s.workflows.RunAutomationWorkflow(ctx, workflowKey, payload, principal)
			return AutomationWorkflowInstructionResult(workflowKey, run, err)
		},
		EmitEvent: func(ctx context.Context, rule automationmodel.AutomationRuleSchema, instruction automationmodel.AutomationInstructionSchema) (map[string]any, error) {
			return s.emitInstructionEvent(ctx, rule, instruction, actionContext, principal)
		},
	}).Execute(execCtx, rule, instruction, AutomationInstructionRenderContext{
		Payload: actionContext.Payload,
		RenderString: func(value any) string {
			return automationruntime.AutomationRenderString(value, actionContext)
		},
		RenderOptionalData: func(value any) (map[string]any, error) {
			return automationruntime.AutomationRenderOptionalData(value, actionContext)
		},
	}, record, principal)
}

func (s *AutomationApplicationService) emitInstructionEvent(ctx context.Context, rule automationmodel.AutomationRuleSchema, instruction automationmodel.AutomationInstructionSchema, render *automationmodel.AutomationRenderContext, principal principalmodel.Principal) (map[string]any, error) {
	eventType := automationruntime.AutomationRenderString(automationruntime.AutomationFirstNonNil(instruction.Config["event_type"], instruction.Config["event"]), render)
	if eventType == "" {
		eventType = strings.TrimSpace(rule.AuditEvent)
	}
	if eventType == "" {
		return nil, automationError(apperror.KindBadRequest, "backend.automation.event_type_required", nil, "instruction", instruction.Key)
	}
	recordID := automationruntime.AutomationRenderString(instruction.Config["record_id"], render)
	if recordID == "" && render != nil && render.Record != nil {
		recordID = automationruntime.AutomationRenderString("$record.id", render)
	}
	metadata, err := automationruntime.AutomationRenderOptionalData(instruction.Config["metadata"], render)
	if err != nil {
		return nil, err
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["automation_rule_key"] = rule.Key
	metadata["instruction_key"] = instruction.Key
	if s.audit != nil {
		s.audit(ctx, eventType, rule.ObjectKey, recordID, principal, "Automation emitted "+eventType, nil, nil, metadata)
	}
	return map[string]any{"event_type": eventType, "object_key": rule.ObjectKey, "record_id": recordID, "metadata": metadata}, nil
}
