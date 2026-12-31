package composition

import (
	"context"
	"fmt"
	"strings"
	"time"

	auditmodel "github.com/domainry/domainry-audit-sdk/contract"
	apperror "github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/requestcontext"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	organizationunit "github.com/domainry/domainry-identity-sdk/organizationunit"
	lifecycleaccess "github.com/domainry/domainry-lifecycle-sdk/access"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	lifecyclehost "github.com/domainry/domainry-lifecycle-sdk/modulehost"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionapplication "github.com/domainry/domainry-runtime/runtime/application/action"
	auditapplication "github.com/domainry/domainry-runtime/runtime/application/auditbinding"
	recordtimerapplication "github.com/domainry/domainry-runtime/runtime/application/recordtimer"
	workflowapplication "github.com/domainry/domainry-runtime/runtime/application/workflow"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	actionpolicy "github.com/domainry/domainry-runtime/runtime/domain/action/policy"
	actionruntime "github.com/domainry/domainry-runtime/runtime/domain/action/runtime"
	actionservice "github.com/domainry/domainry-runtime/runtime/domain/action/service"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
	database "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
)

func assembleActionApplication(records *runtimeAssembly, policy recordQueryPolicy, handlers *runtimeext.ProjectExtensionRegistry, audit func(context.Context, string, string, string, principalmodel.Principal, string, map[string]any)) *actionapplication.ActionApplicationService {
	records.ActionExecutionRuntime.ConfigureFingerprintConflictAudit(func(ctx context.Context, conflict actionruntime.ActionFingerprintConflictAudit) error {
		idempotencyKey := ""
		if conflict.RequestID != "" {
			idempotencyKey = "action_idempotency_conflict:" + conflict.RequestID
		}
		return records.auditApplicationService.AppendAudit(ctx, auditapplication.AuditAppendRequest{
			IdempotencyKey: idempotencyKey, Family: auditmodel.EventFamilyBusinessAction, Event: "action_idempotency_conflict", ObjectKey: conflict.ObjectKey, RecordID: conflict.RecordID,
			Principal: conflict.Principal, Summary: "Action idempotency fingerprint conflict",
			Metadata: map[string]any{
				"action_key": conflict.ActionKey, "request_fingerprint_sha256": conflict.RequestFingerprintSHA256,
				"original_receipt_id": conflict.OriginalReceiptID, "result": "conflict",
				"reason": "idempotency_fingerprint_conflict", "error_code": "backend.idempotency.key_reused",
			},
		})
	})
	pipelineTransitions := newPipelineTransitionApplicationService(records)
	pipelineDescriptor := actionapplication.SystemOperationDescriptor{Key: "pipeline.transition", Matches: pipelineTransitions.IsAction, WriteOperation: "update"}
	systemCatalog := actionapplication.NewRuntimeSystemOperationCatalog(pipelineDescriptor)
	recordHandlers := actionapplication.NewRecordSystemOperationHandlers(actionapplication.RecordSystemOperationDependencies{
		ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) {
			object, ok := records.schema[key]
			return object, ok
		},
		PlanCreateMutation:    records.recordApplicationService.PlanCreateMutation,
		PlanUpdateMutation:    records.recordApplicationService.PlanUpdateMutation,
		PlanDeleteMutation:    records.recordApplicationService.PlanDeleteMutation,
		PlanRestoreMutation:   records.recordApplicationService.PlanRestoreMutation,
		PlanConditionalUpdate: records.recordApplicationService.PlanConditionalUpdateMutation,
	})
	systemExecutor := actionapplication.NewRuntimeSystemOperationExecutor(systemCatalog, recordHandlers,
		actionapplication.SystemOperationBinding{Key: pipelineDescriptor.Key, Handler: func(ctx context.Context, invocation actionmodel.ActionInvocation, action definitionmodel.ActionSchema, payload map[string]any) (actionapplication.ActionExecutionResult, error) {
			result, plans, err := pipelineTransitions.Plan(ctx, action.ObjectKey, invocation.RecordID, action, payload, invocation.Principal)
			if err != nil {
				return actionapplication.ActionExecutionResult{}, err
			}
			commits := make([]transactionmodel.RecordMutationCommit, len(plans))
			for index := range plans {
				commits[index] = plans[index].CanonicalCommit()
			}
			return actionapplication.ActionExecutionResult{Record: &result, Commits: commits}, nil
		}},
	)
	actions := make([]definitionmodel.ActionSchema, 0, len(records.actions))
	for _, action := range records.actions {
		actions = append(actions, action)
	}
	catalog := actionapplication.NewActionCatalog(actions, systemCatalog, handlers)
	assuranceDomain := actionservice.NewActionAssuranceDomainService(records.actionAssuranceStore, nil)
	service := actionapplication.NewActionApplication(actionapplication.ActionApplicationDependencies{
		ExecuteCommittedWorkflows: func(ctx context.Context, intents []workflowmodel.WorkflowExecution, principal principalmodel.Principal) {
			executeCommittedWorkflowIntents(ctx, records, intents, principal)
		},
		Catalog:          catalog,
		SystemOperations: systemExecutor,
		BusinessHandlers: actionapplication.NewBusinessHandlerExecutor(actionapplication.BusinessHandlerExecutionDependencies{
			ProjectKey:        func() string { records.mu.RLock(); defer records.mu.RUnlock(); return records.templateID },
			RuntimeInstanceID: records.runtimeInstanceID,
			ApplicationKey:    records.applicationKey,
			OrderedClaims:     records.recordApplicationService,
			RecordTimers:      records.recordTimerService,
			ActionScopeAllows: func(ctx context.Context, actor principalmodel.Principal, action definitionmodel.ActionSchema, recordID string) (bool, error) {
				resource, verb := definitionmodel.ActionPermissionSubject(action)
				if resource != action.ObjectKey || verb == "" {
					return false, nil
				}
				if recordID != "" {
					return records.recordApplicationService.RecordScopeAllowsAction(ctx, resource, recordID, verb, actor)
				}
				// Full-stream reconciliation requires the Action's unrestricted
				// data scope. An account owner's grant does not cover the stream.
				object, err := records.RecordQueryPolicyDomainService.ObjectForAction(actor, resource, verb)
				if err != nil {
					return false, err
				}
				q := records.RecordQueryPolicyDomainService.NormalizeListQueryForAction(object, recordmodel.RecordListQuery{}, actor, verb)
				return q.AuthorizationMode == recordmodel.RecordQueryAuthorizationUnrestricted && q.AuthorizationDiagnostic == nil, nil
			},
			RuntimeRevision:                   records.actionRuntimeRevision,
			ProjectRevision:                   records.actionProjectRevision,
			ApplicationSchemaRevision:         records.actionMetadataRevision,
			ResolveApplicationConfiguration:   resolveActionApplicationConfiguration(records),
			GetDisplayRecord:                  records.recordApplicationService.GetRecordLocalized,
			ListDisplayRecords:                records.recordApplicationService.ListRecords,
			PlanLocalizedCreate:               records.recordApplicationService.PlanLocalizedCreate,
			PlanLocalizedUpdate:               records.recordApplicationService.PlanLocalizedUpdate,
			GetRecord:                         records.recordApplicationService.GetRecordForAction,
			GetRecordForUpdate:                records.recordApplicationService.GetRecordForUpdateForAction,
			ListRecords:                       records.recordApplicationService.ListRecordsForAction,
			PlanCreateMutation:                records.recordApplicationService.PlanCreateMutation,
			PlanUpdateMutation:                records.recordApplicationService.PlanUpdateMutation,
			PlanConditionalUpdate:             records.recordApplicationService.PlanConditionalUpdateMutation,
			PlanConditionalUpdateLockedRecord: records.recordApplicationService.PlanConditionalUpdateLockedRecord,
			PlanDeleteMutation:                records.recordApplicationService.PlanDeleteMutation,
			PlanRestoreMutation:               records.recordApplicationService.PlanRestoreMutation,
			ValidateDurableIntent: func(ctx context.Context, intent runtimeext.DurableIntent, principal principalmodel.Principal) error {
				if records.publicationHandoffService == nil {
					return apperror.New(apperror.KindInternal, "backend.action.durable_intent_validator_required", nil, nil)
				}
				return records.publicationHandoffService.ValidateActionDurableIntent(ctx, intent, principal)
			},
			CompileNotification: compileActionNotification(records),
			FindIdentityUser: func(ctx context.Context, userID string) (identitysdk.User, bool, error) {
				if records.identityProjection == nil {
					return identitysdk.User{}, false, apperror.New(apperror.KindUnavailable, "backend.identity.projection_unavailable", nil, nil)
				}
				return records.identityProjection.FindUser(ctx, identitysdk.UserLookup{UserID: identitysdk.SubjectID(userID)})
			},
			VerifyFileClean:     records.verifyFileClean,
			OpenVerifiedFile:    records.openVerifiedFile,
			IssueFileDownload:   records.issueFileDownload,
			CreateDerivedFile:   records.createDerivedFile,
			IngestUploadedFile:  records.ingestUploadedFile,
			InspectUploadedFile: records.inspectUploadedFile,
			ReadKnowledgeFile:   records.readKnowledgeFile,
			BindKnowledgeFile:   records.bindKnowledgeFile,
			StageBusinessJob: func(ctx context.Context, tenantID string, principal principalmodel.Principal, request runtimeext.BusinessJobRequest) (transactionmodel.RecordMutationCommit, runtimeext.BusinessJobReceipt, error) {
				if records.recordTimerService == nil {
					return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, apperror.New(apperror.KindInternal, "backend.business_job.unavailable", nil, nil)
				}
				targetAction, ok := records.actions[request.ActionKey]
				if !ok {
					return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, apperror.New(apperror.KindBadRequest, "backend.business_job.action_not_found", nil, map[string]string{"action": request.ActionKey})
				}
				if strings.TrimSpace(targetAction.ObjectKey) != strings.TrimSpace(request.ObjectKey) {
					return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, apperror.New(apperror.KindBadRequest, "backend.business_job.target_invalid", nil, map[string]string{"action": request.ActionKey, "object": request.ObjectKey})
				}
				maxAttempts := request.MaxAttempts
				if maxAttempts == 0 {
					maxAttempts = 5
				}
				retryDelay := request.RetryDelaySeconds
				if retryDelay == 0 {
					retryDelay = 5
				}
				retryMaxDelay := request.RetryMaxDelaySeconds
				if retryMaxDelay == 0 {
					retryMaxDelay = 300
				}
				schedule := recordtimerapplication.RecordTimerSchedule{
					TimerKey: request.JobKey, ObjectKey: request.ObjectKey, RecordID: request.RecordID, Purpose: "business_job:" + request.ActionKey,
					ScheduleMode: "absolute", DueAt: records.workerDependencies.Clock.Now(), Timezone: "UTC", TargetType: "action", TargetKey: request.ActionKey,
					PayloadJSON: string(request.Payload), MaxAttempts: maxAttempts, RetryDelaySeconds: retryDelay, RetryMaxDelaySeconds: retryMaxDelay,
				}
				if workload := principal.Workload; workload != nil {
					workflowKey := strings.TrimSpace(workload.WorkflowKey)
					if !principal.Known || principal.AccessBundle == nil || strings.TrimSpace(principal.TenantID) != strings.TrimSpace(tenantID) ||
						workflowKey == "" || strings.TrimSpace(principal.UserID) != string(identitysdk.WorkflowWorkloadSubjectID(workflowKey)) || strings.TrimSpace(principal.RoleKey) == "" ||
						strings.TrimSpace(workload.DefinitionVersionID) == "" || workload.DefinitionVersion <= 0 || strings.TrimSpace(workload.ReleaseID) == "" || strings.TrimSpace(workload.ReleaseDigest) == "" {
						return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, apperror.New(apperror.KindForbidden, "backend.business_job.workload_invalid", nil, nil)
					}
					schedule.WorkloadKey, schedule.WorkloadDefinitionVersionID = workflowKey, strings.TrimSpace(workload.DefinitionVersionID)
					schedule.WorkloadDefinitionVersion, schedule.WorkloadRoleKey = workload.DefinitionVersion, strings.TrimSpace(principal.RoleKey)
					schedule.WorkloadInitiatorSubjectID = strings.TrimSpace(string(workload.InitiatorSubjectID))
				}
				commit, err := records.recordTimerService.BuildRecordTimerMutation(ctx, tenantID, schedule, records.workerDependencies.Clock.Now())
				if err != nil {
					return transactionmodel.RecordMutationCommit{}, runtimeext.BusinessJobReceipt{}, err
				}
				return commit, runtimeext.BusinessJobReceipt{JobID: commit.Record.RecordID}, nil
			},
			ObjectForKey: func(key string) (definitionmodel.ObjectSchema, bool) {
				object, ok := records.schema[strings.TrimSpace(key)]
				return object, ok
			},
			NormalizeAggregateQuery: func(object definitionmodel.ObjectSchema, query recordmodel.RecordListQuery, principal principalmodel.Principal) recordmodel.RecordListQuery {
				return records.RecordQueryPolicyDomainService.NormalizeListQueryForAction(object, query, principal, "read")
			},
			TenantAggregateCatalog:    records.tenantAggregateCatalog,
			TenantActiveResolver:      records.tenantActiveResolver,
			TenantUsageResolver:       records.tenantUsageResolver,
			TenantAggregateRepository: records.tenantAggregateRepository,
			AuditTenantAggregate: func(ctx context.Context, value actionapplication.TenantAggregateAudit) error {
				return records.auditApplicationService.AppendAudit(ctx, auditapplication.AuditAppendRequest{
					Family: auditmodel.EventFamilyBusinessAction, Event: "action_cross_tenant_aggregate", ObjectKey: value.ObjectKey, Principal: value.Principal, Summary: "Executed controlled cross-Tenant aggregate",
					Metadata: map[string]any{
						"action_key": value.ActionKey, "capability_key": value.CapabilityKey, "outcome": value.Outcome, "error_code": value.ErrorCode,
						"scope_sha256": value.ScopeSHA256, "tenant_count": value.TenantCount, "source_row_count": value.SourceRowCount, "result_row_count": value.ResultRowCount,
					},
				})
			},
			AuditTenantIdentityUsage: func(ctx context.Context, value actionapplication.TenantIdentityUsageAudit) error {
				return records.auditApplicationService.AppendAudit(ctx, auditapplication.AuditAppendRequest{
					Family: auditmodel.EventFamilyBusinessAction, Event: "action_tenant_identity_usage", Principal: value.Principal, Summary: "Read controlled Tenant identity usage aggregates",
					Metadata: map[string]any{
						"action_key": value.ActionKey, "outcome": value.Outcome, "error_code": value.ErrorCode,
						"scope_sha256": value.ScopeSHA256, "tenant_count": value.TenantCount,
					},
				})
			},
			StageWorkflowWithdrawal: func(ctx context.Context, request runtimeext.WorkflowWithdrawal, callerKey string, principal principalmodel.Principal) (transactionmodel.WorkflowWithdrawalCommit, error) {
				if records.workflowApplicationService == nil {
					return transactionmodel.WorkflowWithdrawalCommit{}, apperror.New(apperror.KindInternal, "backend.action.workflow_withdrawal_unavailable", nil, nil)
				}
				return records.workflowApplicationService.StageWorkflowWithdrawal(ctx, request, callerKey, principal)
			},
			ReadWorkflowAgentTaskEvidence: func(ctx context.Context, request runtimeext.WorkflowAgentTaskEvidenceRequest, invocation actionmodel.ActionInvocation) (runtimeext.WorkflowAgentTaskEvidence, error) {
				if records.workflowApplicationService == nil {
					return runtimeext.WorkflowAgentTaskEvidence{}, apperror.New(apperror.KindUnavailable, runtimeext.WorkflowAgentTaskEvidenceUnavailableErrorCode, nil, nil)
				}
				return records.workflowApplicationService.ReadActionAgentTaskEvidence(ctx, request, workflowapplication.WorkflowActionAgentEvidenceScope{TenantID: invocation.Principal.TenantID, ProcessID: invocation.ProcessID, CurrentNodeID: invocation.NodeID, CurrentActionKey: invocation.ActionKey, ObjectKey: invocation.ObjectKey, RecordID: invocation.RecordID})
			},
			AllocateBusinessNumber: records.businessNumberAllocator,
			StageWorkflowStart: func(ctx context.Context, request workflowmodel.WorkflowRouteStartRequest, principal principalmodel.Principal) (transactionmodel.WorkflowStartCommit, error) {
				if records.workflowApplicationService == nil {
					return transactionmodel.WorkflowStartCommit{}, apperror.New(apperror.KindInternal, "backend.action.workflow_start_unavailable", nil, nil)
				}
				return records.workflowApplicationService.StageWorkflowRouteStart(ctx, request, principal)
			},
			TenantIdentityUsageCursor: records.tenantIdentityUsageCursor,
			AuthorizeTenantIdentityUsage: func(ctx context.Context, accessToken string) (identitysdk.TenantIdentityUsageAuthorization, error) {
				if records.tenantIdentityUsageBinder == nil {
					return identitysdk.TenantIdentityUsageAuthorization{}, apperror.New(apperror.KindInternal, "identity.tenant_usage_authority_required", nil, nil)
				}
				return records.tenantIdentityUsageBinder.AuthorizeTenantIdentityUsage(ctx, identitysdk.TenantIdentityUsageAuthorizationRequest{AccessToken: accessToken})
			},
			ResolveRecordTargetOrganization: func(ctx context.Context, action definitionmodel.ActionSchema, invocation actionmodel.ActionInvocation) (string, error) {
				object, ok := records.schema[strings.TrimSpace(action.ObjectKey)]
				if !ok || strings.TrimSpace(invocation.RecordID) == "" {
					return "", apperror.New(apperror.KindNotFound, "backend.record.not_found", nil, nil)
				}
				operation := actionpolicy.ActionName(action)
				if _, err := records.RecordQueryPolicyDomainService.ObjectForAction(invocation.Principal, object.Key, operation); err != nil {
					return "", err
				}
				query := records.RecordQueryPolicyDomainService.NormalizeListQueryForAction(object, recordmodel.RecordListQuery{Pagination: recordmodel.OffsetPage(1, 1), Filters: map[string]any{"record_id__in": []any{strings.TrimSpace(invocation.RecordID)}},
					LockIntent: recordmodel.RecordQueryLockForUpdate,
				}, invocation.Principal, operation)
				page, err := records.recordRepo.ListRecords(ctx, invocation.Principal.TenantID, object, query)
				if err != nil {
					return "", err
				}
				if len(page.Items) != 1 || strings.TrimSpace(page.Items[0].OwnerOrgID) == "" {
					return "", apperror.New(apperror.KindNotFound, "backend.record.not_found", nil, nil)
				}
				return strings.TrimSpace(page.Items[0].OwnerOrgID), nil
			},
			BindOrganizationUnitDelivery: func(ctx context.Context) (organizationunit.Delivery, error) {
				if records.organizationUnitDeliveryBinder == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.organization_unit_delivery_transaction_required", nil, nil)
				}
				executor := database.ActionExecutionTransaction(ctx)
				if executor == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.organization_unit_delivery_transaction_required", nil, nil)
				}
				return records.organizationUnitDeliveryBinder.BindOrganizationUnitDeliveryUnitOfWork(identitysdk.EmbeddedTransaction{Executor: executor})
			},
			BindIdentityHandlerDelivery: func(ctx context.Context) (identitysdk.HandlerDelivery, error) {
				if records.identityHandlerDeliveryBinder == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.handler_delivery_transaction_required", nil, nil)
				}
				executor := database.ActionExecutionTransaction(ctx)
				if executor == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.handler_delivery_transaction_required", nil, nil)
				}
				return records.identityHandlerDeliveryBinder.BindHandlerDeliveryUnitOfWork(identitysdk.EmbeddedTransaction{Executor: executor})
			},
			StageApprovedAccountErasure: func(ctx context.Context, approval lifecyclecontract.AccountErasureApproval) (lifecyclemodel.SubjectRequest, error) {
				executor := database.ActionExecutionTransaction(ctx)
				if records.accountErasures == nil || executor == nil {
					return lifecyclemodel.SubjectRequest{}, apperror.New(apperror.KindInternal, "backend.account_erasure.transaction_required", nil, nil)
				}
				ctx = lifecyclehost.WithExecutor(requestcontext.WithTenantID(ctx, approval.TenantID), executor)
				return records.accountErasures.StageApprovedAccountErasure(ctx, approval, lifecycleaccess.NewSystemScope(lifecycleaccess.SystemScopeGlobal, "stage approved project account erasure"))
			},
			GetAccountErasure: func(ctx context.Context, reference lifecyclecontract.AccountErasureReference) (lifecyclemodel.SubjectRequest, error) {
				if records.accountErasures == nil {
					return lifecyclemodel.SubjectRequest{}, apperror.New(apperror.KindInternal, "backend.account_erasure.unavailable", nil, nil)
				}
				executor := database.ActionExecutionTransaction(ctx)
				if executor == nil {
					return lifecyclemodel.SubjectRequest{}, apperror.New(apperror.KindInternal, "backend.account_erasure.transaction_required", nil, nil)
				}
				ctx = lifecyclehost.WithExecutor(requestcontext.WithTenantID(ctx, reference.TenantID), executor)
				return records.accountErasures.GetAccountErasure(ctx, reference, lifecycleaccess.NewSystemScope(lifecycleaccess.SystemScopeGlobal, "read project account erasure receipt"))
			},
			BindTenantIdentityUsage: func(ctx context.Context) (identitysdk.TenantIdentityUsageAggregate, error) {
				if records.tenantIdentityUsageBinder == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.tenant_usage_transaction_required", nil, nil)
				}
				executor := database.ActionExecutionTransaction(ctx)
				if executor == nil {
					return nil, apperror.New(apperror.KindInternal, "identity.tenant_usage_transaction_required", nil, nil)
				}
				return records.tenantIdentityUsageBinder.BindTenantIdentityUsageUnitOfWork(identitysdk.EmbeddedTransaction{Executor: executor})
			},
			ResolveProfileBindingField: func(bindingKey, objectKey string) (string, bool) {
				for _, extension := range records.identityProfileExtensions {
					if strings.TrimSpace(extension.BusinessIdentity.Key) == strings.TrimSpace(bindingKey) && strings.TrimSpace(extension.ObjectKey) == strings.TrimSpace(objectKey) {
						field := strings.TrimSpace(extension.IdentityRelationField)
						return field, field != ""
					}
				}
				return "", false
			},
		}),
		Authorization:         actionapplication.ActionAuthorization{ObjectForAction: records.RecordQueryPolicyDomainService.ObjectForAction},
		ReceiptRecordReadable: records.recordApplicationService.RecordScopeAllows,
		Assurance:             actionapplication.ActionAssurance{Validate: actionAssuranceValidator(records, assuranceDomain, audit)},
		UnitOfWork:            actionapplication.NewActionUnitOfWorkManager(records.ActionExecutionRuntime),
		ProjectRecord: func(ctx context.Context, principal principalmodel.Principal, objectKey string, record recordmodel.Record) (recordmodel.Record, error) {
			object, ok := records.schema[strings.TrimSpace(objectKey)]
			if !ok {
				return recordmodel.Record{}, apperror.New(apperror.KindInternal, "backend.action.output_object_missing", nil, map[string]string{"object": objectKey})
			}
			projected, err := records.recordApplicationService.ProjectRecordFields(ctx, principal, object, []recordmodel.Record{record}, "read")
			if err != nil {
				return recordmodel.Record{}, err
			}
			if len(projected) != 1 {
				return recordmodel.Record{}, apperror.New(apperror.KindInternal, "backend.action.output_projection_invalid", nil, map[string]string{"object": objectKey})
			}
			return projected[0], nil
		},
		ProjectOutput: func(ctx context.Context, principal principalmodel.Principal, action definitionmodel.ActionSchema, output map[string]any) (map[string]any, error) {
			return actionapplication.ProjectBusinessHandlerOutput(ctx, principal, action, output, func(objectKey string) (definitionmodel.ObjectSchema, bool) {
				object, ok := records.schema[objectKey]
				return object, ok
			})
		},
		Audit: actionapplication.ActionAudit{
			AppendAttempt: records.auditApplicationService.AppendAudit,
			Bulk: func(ctx context.Context, result actionmodel.ActionBulkResult, recordIDs []string, principal principalmodel.Principal) {
				audit(ctx, "record_bulk_action_executed", result.ObjectKey, "", principal, "Executed bulk action "+result.ActionKey, map[string]any{"action_key": result.ActionKey, "total": result.Total, "succeeded": result.Succeeded, "failed": result.Failed, "record_ids": recordIDs})
			},
		},
	})
	_ = policy
	return service
}

func compileActionNotification(records *runtimeAssembly) func(context.Context, runtimeext.NotificationIntent, principalmodel.Principal) (notificationmodel.NotificationEvent, error) {
	return func(ctx context.Context, intent runtimeext.NotificationIntent, principal principalmodel.Principal) (notificationmodel.NotificationEvent, error) {
		if records == nil || records.recordNotificationCompiler == nil || records.identityProjection == nil {
			return notificationmodel.NotificationEvent{}, apperror.New(apperror.KindInternal, "backend.notification.action_compiler_required", nil, nil)
		}
		for _, recipient := range intent.RecipientUserIDs {
			_, found, err := records.identityProjection.FindUser(ctx, identitysdk.UserLookup{UserID: identitysdk.SubjectID(strings.TrimSpace(recipient))})
			if err != nil {
				return notificationmodel.NotificationEvent{}, err
			}
			if !found {
				return notificationmodel.NotificationEvent{}, apperror.New(apperror.KindBadRequest, "backend.notification.recipient_invalid", nil, nil)
			}
		}
		variables := make(map[string]any, len(intent.Variables))
		for _, variable := range intent.Variables {
			variables[strings.TrimSpace(variable.Key)] = variable.Value()
		}
		return records.recordNotificationCompiler(notificationmodel.NotificationIntent{
			TenantID: principal.TenantID, SourceEventID: strings.TrimSpace(intent.SourceEventID), EventType: strings.TrimSpace(intent.EventType),
			RecipientUserIDs: append([]string(nil), intent.RecipientUserIDs...), SubjectType: strings.TrimSpace(intent.SubjectObjectKey), SubjectID: strings.TrimSpace(intent.SubjectRecordID), SubjectVersion: strings.TrimSpace(intent.SubjectVersion),
			DedupeKey: strings.TrimSpace(intent.DedupeKey), GroupKey: strings.TrimSpace(intent.GroupKey), ActionState: strings.ToLower(strings.TrimSpace(intent.ActionState)), AlertState: func() string {
				if state := strings.ToLower(strings.TrimSpace(intent.AlertState)); state != "" {
					return state
				}
				if intent.Alert {
					return notificationmodel.NotificationAlertFiring
				}
				return ""
			}(), ExpiresAt: func() string {
				if intent.ExpiresAt.IsZero() {
					return ""
				}
				return intent.ExpiresAt.UTC().Format(time.RFC3339Nano)
			}(), OccurredAt: intent.OccurredAt.UTC().Format(time.RFC3339Nano), Variables: variables,
		})
	}
}

func actionAssuranceValidator(records *runtimeAssembly, assurance *actionservice.ActionAssuranceDomainService, audit func(context.Context, string, string, string, principalmodel.Principal, string, map[string]any)) func(context.Context, actionmodel.ActionInvocation) (map[string]string, error) {
	return func(ctx context.Context, invocation actionmodel.ActionInvocation) (map[string]string, error) {
		action, exists := records.actions[invocation.ActionKey]
		if !exists || action.AssurancePolicy == nil || len(action.AssurancePolicy.RequiredMethods) == 0 {
			return nil, nil
		}
		if actionAssuranceOnlyNormalLogin(action.AssurancePolicy.RequiredMethods) {
			audit(ctx, "action_assurance_succeeded", invocation.ObjectKey, invocation.RecordID, invocation.Principal, "Action assurance verified", map[string]any{"action_key": action.Key, "methods": definitionmodel.ActionAssuranceNormalLogin})
			return map[string]string{"methods": definitionmodel.ActionAssuranceNormalLogin}, nil
		}
		if strings.TrimSpace(invocation.AssuranceToken) == "" {
			appErr := apperror.New(apperror.KindForbidden, "backend.action.assurance_required", nil, map[string]string{
				"action_key": action.Key, "object_key": invocation.ObjectKey, "record_id": invocation.RecordID,
				"required_methods": strings.Join(action.AssurancePolicy.RequiredMethods, ","),
			})
			audit(ctx, "action_assurance_denied", invocation.ObjectKey, invocation.RecordID, invocation.Principal, "Action assurance required", map[string]any{"action_key": action.Key, "required_methods": action.AssurancePolicy.RequiredMethods, "error_code": apperror.CodeOf(appErr)})
			return nil, appErr
		}
		evidence, err := assurance.ValidateAndConsume(ctx, action, invocation.Principal.TenantID, invocation.Principal.UserID, invocation.ObjectKey, invocation.RecordID, invocation.Input, invocation.AssuranceToken)
		if err != nil {
			appErr := apperror.FromError(apperror.KindForbidden, err)
			audit(ctx, "action_assurance_denied", invocation.ObjectKey, invocation.RecordID, invocation.Principal, "Action assurance denied", map[string]any{"action_key": action.Key, "error_code": apperror.CodeOf(appErr)})
			return nil, appErr
		}
		if actionAssuranceContains(action.AssurancePolicy.RequiredMethods, definitionmodel.ActionAssuranceWorkflowApproval) {
			object := records.schema[invocation.ObjectKey]
			record, found, getErr := records.recordRepo.GetRecord(ctx, invocation.Principal.TenantID, object, invocation.RecordID)
			if getErr != nil {
				return nil, getErr
			}
			if !found || fmt.Sprint(record.Data[action.AssurancePolicy.ApprovalVersionField]) != evidence.ApprovalVersion || fmt.Sprint(record.Data[action.AssurancePolicy.ApprovalHashField]) != evidence.ApprovalHash {
				appErr := apperror.New(apperror.KindConflict, "backend.action.assurance_approval_stale", nil, nil)
				audit(ctx, "action_assurance_denied", invocation.ObjectKey, invocation.RecordID, invocation.Principal, "Action approval assurance became stale", map[string]any{"action_key": action.Key, "grant_id": evidence.GrantID, "error_code": apperror.CodeOf(appErr)})
				return nil, appErr
			}
		}
		audit(ctx, "action_assurance_succeeded", invocation.ObjectKey, invocation.RecordID, invocation.Principal, "Action assurance verified", map[string]any{"action_key": action.Key, "grant_id": evidence.GrantID, "methods": evidence.Methods, "approval_version": evidence.ApprovalVersion, "approval_hash": evidence.ApprovalHash})
		return map[string]string{"grant_id": evidence.GrantID, "methods": strings.Join(evidence.Methods, ","), "approval_version": evidence.ApprovalVersion, "approval_hash": evidence.ApprovalHash, "payload_digest": evidence.Facts["payload_digest"]}, nil
	}
}

func actionAssuranceOnlyNormalLogin(methods []string) bool {
	return len(methods) == 1 && strings.TrimSpace(methods[0]) == definitionmodel.ActionAssuranceNormalLogin
}

func actionAssuranceContains(methods []string, expected string) bool {
	for _, method := range methods {
		if strings.TrimSpace(method) == expected {
			return true
		}
	}
	return false
}
