package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"

	connector "github.com/domainry/domainry-connector-sdk"
	"github.com/domainry/domainry-foundation/apperror"
	"github.com/domainry/domainry-foundation/mutation"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	organizationunit "github.com/domainry/domainry-identity-sdk/organizationunit"
	lifecyclecontract "github.com/domainry/domainry-lifecycle-sdk/contract"
	lifecyclemodel "github.com/domainry/domainry-lifecycle-sdk/model"
	notificationmodel "github.com/domainry/domainry-notification-sdk/contract"
	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	actionmodel "github.com/domainry/domainry-runtime/runtime/domain/action/model"
	definitionmodel "github.com/domainry/domainry-runtime/runtime/domain/definition/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	tenantaggregatecontract "github.com/domainry/domainry-runtime/runtime/domain/tenantaggregate/contract"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
	workflowmodel "github.com/domainry/domainry-runtime/runtime/domain/workflow/model"
)

type ActionExecutionResult struct {
	DisplayRead    bool
	LedgerAccessed bool
	Record         *actionmodel.ActionResult
	Object         *actionmodel.ActionObjectResult
	Commits        []transactionmodel.RecordMutationCommit
	PostCommit     func(*actionmodel.ActionInvocationResult)
}

type BusinessHandlerExecutionDependencies struct {
	RecordTimers                      ProjectRecordTimers
	OrderedClaims                     OrderedClaimRecords
	GetDisplayRecord                  func(context.Context, string, string, string, string, principalmodel.Principal) (recordmodel.Record, error)
	ListDisplayRecords                func(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error)
	PlanLocalizedCreate               func(context.Context, string, map[string]any, recordmodel.RecordTranslations, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	PlanLocalizedUpdate               func(context.Context, string, string, map[string]any, recordmodel.RecordTranslations, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	ActionScopeAllows                 func(context.Context, principalmodel.Principal, definitionmodel.ActionSchema, string) (bool, error)
	ProjectKey                        func() string
	RuntimeInstanceID                 string
	ApplicationKey                    string
	RuntimeRevision                   string
	ProjectRevision                   string
	ApplicationSchemaRevision         string
	ApplicationTimeZone               string
	ResolveApplicationConfiguration   func(context.Context, principalmodel.Principal) (ApplicationExecutionConfiguration, error)
	ResolveMetadataRevision           func(context.Context, principalmodel.Principal) (string, error)
	GetRecord                         func(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error)
	GetRecordForUpdate                func(context.Context, string, string, principalmodel.Principal) (recordmodel.Record, error)
	ListRecords                       func(context.Context, string, recordmodel.RecordListQuery, principalmodel.Principal) (recordmodel.RecordPageResult, error)
	PlanCreateMutation                func(context.Context, string, map[string]any, string, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	PlanUpdateMutation                func(context.Context, string, string, map[string]any, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	PlanConditionalUpdate             func(context.Context, string, string, transactionmodel.ConditionalUpdateInput, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	PlanConditionalUpdateLockedRecord func(context.Context, string, recordmodel.Record, transactionmodel.ConditionalUpdateInput, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	PlanDeleteMutation                func(context.Context, string, string, string, principalmodel.Principal) ([]transactionmodel.MutationPlan, error)
	PlanRestoreMutation               func(context.Context, string, string, string, principalmodel.Principal) (transactionmodel.MutationPlan, recordmodel.Record, error)
	ValidateDurableIntent             func(context.Context, runtimeext.DurableIntent, principalmodel.Principal) error
	CompileNotification               func(context.Context, runtimeext.NotificationIntent, principalmodel.Principal) (notificationmodel.NotificationEvent, error)
	FindIdentityUser                  func(context.Context, string) (identitysdk.User, bool, error)
	VerifyFileClean                   func(context.Context, string, runtimeext.FileVerificationRequest) (runtimeext.FileVerificationEvidence, error)
	OpenVerifiedFile                  func(context.Context, string, runtimeext.VerifiedFileRequest) (runtimeext.VerifiedFile, error)
	IssueFileDownload                 func(context.Context, string, runtimeext.Principal, runtimeext.FileDownloadRequest) (runtimeext.FileDownloadTicket, error)
	CreateDerivedFile                 func(context.Context, string, principalmodel.Principal, runtimeext.DerivedFileRequest, recordmodel.RecordFileFieldPolicy) (runtimeext.DerivedFileEvidence, error)
	IngestUploadedFile                func(context.Context, string, principalmodel.Principal, runtimeext.UploadedFileRequest, recordmodel.RecordFileFieldPolicy) (runtimeext.FileVerificationEvidence, error)
	InspectUploadedFile               func(context.Context, string, principalmodel.Principal, runtimeext.UploadedFileInspection) (runtimeext.FileVerificationEvidence, error)
	ReadKnowledgeFile                 func(context.Context, string, runtimeext.Principal, runtimeext.KnowledgeFileReadRequest) (runtimeext.KnowledgeFileEvidence, error)
	BindKnowledgeFile                 func(context.Context, string, runtimeext.Principal, runtimeext.KnowledgeFileBindingRequest) error
	StageBusinessJob                  func(context.Context, string, principalmodel.Principal, runtimeext.BusinessJobRequest) (transactionmodel.RecordMutationCommit, runtimeext.BusinessJobReceipt, error)
	ObjectForKey                      func(string) (definitionmodel.ObjectSchema, bool)
	NormalizeAggregateQuery           func(definitionmodel.ObjectSchema, recordmodel.RecordListQuery, principalmodel.Principal) recordmodel.RecordListQuery
	TenantAggregateCatalog            tenantaggregatecontract.Catalog
	TenantActiveResolver              tenantaggregatecontract.ActiveResolver
	TenantUsageResolver               tenantaggregatecontract.UsageResolver
	TenantAggregateRepository         tenantaggregatecontract.Repository
	AuditTenantAggregate              func(context.Context, TenantAggregateAudit) error
	AuditTenantIdentityUsage          func(context.Context, TenantIdentityUsageAudit) error
	TenantIdentityUsageCursor         TenantIdentityUsageCursorCodec
	AuthorizeTenantIdentityUsage      func(context.Context, string) (identitysdk.TenantIdentityUsageAuthorization, error)
	ResolveRecordTargetOrganization   func(context.Context, definitionmodel.ActionSchema, actionmodel.ActionInvocation) (string, error)
	BindOrganizationUnitDelivery      func(context.Context) (organizationunit.Delivery, error)
	BindIdentityHandlerDelivery       func(context.Context) (identitysdk.HandlerDelivery, error)
	StageApprovedAccountErasure       func(context.Context, lifecyclecontract.AccountErasureApproval) (lifecyclemodel.SubjectRequest, error)
	GetAccountErasure                 func(context.Context, lifecyclecontract.AccountErasureReference) (lifecyclemodel.SubjectRequest, error)
	BindTenantIdentityUsage           func(context.Context) (identitysdk.TenantIdentityUsageAggregate, error)
	ResolveProfileBindingField        func(string, string) (string, bool)
	StageWorkflowWithdrawal           func(context.Context, runtimeext.WorkflowWithdrawal, string, principalmodel.Principal) (transactionmodel.WorkflowWithdrawalCommit, error)
	StageWorkflowStart                func(context.Context, workflowmodel.WorkflowRouteStartRequest, principalmodel.Principal) (transactionmodel.WorkflowStartCommit, error)
	ReadWorkflowAgentTaskEvidence     func(context.Context, runtimeext.WorkflowAgentTaskEvidenceRequest, actionmodel.ActionInvocation) (runtimeext.WorkflowAgentTaskEvidence, error)
	AllocateBusinessNumber            func(context.Context, runtimeext.BusinessNumberAllocation) (runtimeext.BusinessNumberResult, error)
}

type BusinessHandlerExecutor struct {
	dependencies BusinessHandlerExecutionDependencies
}

func NewBusinessHandlerExecutor(dependencies BusinessHandlerExecutionDependencies) *BusinessHandlerExecutor {
	dependencies.RuntimeRevision = strings.TrimSpace(dependencies.RuntimeRevision)
	dependencies.ProjectRevision = strings.TrimSpace(dependencies.ProjectRevision)
	dependencies.ApplicationSchemaRevision = strings.TrimSpace(dependencies.ApplicationSchemaRevision)
	return &BusinessHandlerExecutor{dependencies: dependencies}
}

func (e *BusinessHandlerExecutor) execute(ctx context.Context, governed governedActionExecution) (ActionExecutionResult, error) {
	invocation, action := governed.invocation, governed.entry.Definition
	binding, payload, executionID := governed.entry.HandlerBinding, governed.payload, governed.executionID
	if e == nil || binding.Handler == nil {
		return ActionExecutionResult{}, apperror.New(apperror.KindInternal, "backend.action.business_handler_executor_required", nil, map[string]string{"action": action.Key})
	}
	descriptor := binding.Descriptor
	if strings.TrimSpace(descriptor.ActionKey) != strings.TrimSpace(action.Key) {
		return ActionExecutionResult{}, apperror.New(apperror.KindInternal, "backend.action.handler_contract_mismatch", nil, map[string]string{"action": action.Key})
	}
	if governed.unitOfWork == nil {
		return ActionExecutionResult{}, apperror.New(apperror.KindInternal, "backend.action.execution_phase_required", nil, map[string]string{"action": action.Key})
	}
	identity, timeZone, err := e.executionConfiguration(governed.unitOfWork.executionContext(ctx), invocation, action, descriptor, executionID)
	if err != nil {
		return ActionExecutionResult{}, err
	}
	session := &businessActionExecution{
		timer:                        timerExecution{grant: descriptor.RecordTimer},
		claim:                        claimExecution{grant: descriptor.OrderedClaim},
		businessNumber:               businessNumberExecution{grant: cloneBusinessNumberCapability(descriptor.BusinessNumber)},
		dependencies:                 e.dependencies,
		identity:                     identity,
		applicationTimeZone:          timeZone,
		principal:                    toRuntimeextPrincipal(invocation.Principal),
		tenant:                       runtimeext.Tenant{ID: invocation.Principal.TenantID},
		invocation:                   invocation,
		action:                       action,
		unitOfWork:                   governed.unitOfWork,
		connectorGrants:              append([]runtimeext.ActionConnectorCapability(nil), descriptor.ConnectorCapabilities...),
		notificationGrants:           append([]string(nil), descriptor.NotificationEventTypes...),
		fileGrants:                   append([]string(nil), descriptor.FileCapabilities...),
		objectGrants:                 append([]runtimeext.ActionObjectCapability(nil), descriptor.ObjectCapabilities...),
		aggregateGrants:              append([]runtimeext.CrossTenantAggregateCapability(nil), descriptor.CrossTenantAggregates...),
		targetGrant:                  cloneTargetOrganizationCapability(descriptor.TargetOrganization),
		organizationUnitGrant:        cloneOrganizationUnitDeliveryCapability(descriptor.OrganizationUnitDelivery),
		identityGrant:                cloneIdentityHandlerDeliveryCapability(descriptor.IdentityHandlerDelivery),
		accountErasureGrant:          cloneAccountErasureCapability(descriptor.AccountErasure),
		organizationUnitCatalogGrant: cloneOrganizationUnitCatalogCapability(descriptor.OrganizationUnitCatalog),
		tenantUsageGrant:             cloneTenantIdentityUsageCapability(descriptor.TenantIdentityUsage),
		workflowGrants:               cloneWorkflowGrants(descriptor.Workflows),
	}
	if requestIdentity, ok := identitysdk.RequestIdentityFromContext(ctx); ok {
		session.requestIdentity = requestIdentity
	}
	if err := session.checkSourceRecord(ctx); err != nil {
		return ActionExecutionResult{}, err
	}
	if err := session.initializeTargetOrganization(ctx); err != nil {
		return ActionExecutionResult{}, err
	}
	rawOutput, err := invokeBusinessHandler(ctx, binding.Handler, session, governed.nativeInput, action, payload)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ActionExecutionResult{}, err
		}
		var appError *apperror.AppError
		var businessConflict *mutation.PolicyConflictError
		var conflict *mutation.MutationConflictError
		var transient *mutation.TransactionTransientError
		if errors.As(err, &appError) || errors.As(err, &businessConflict) || errors.As(err, &conflict) || errors.As(err, &transient) || mutation.IsTransactionCommitUnknown(err) {
			return ActionExecutionResult{}, err
		}
		if classification, classified := connector.ErrorClassificationOf(err); classified {
			if code, coded := connector.ProviderErrorCodeOf(err); coded {
				kind := apperror.KindUnavailable
				if classification == connector.ErrorPermanent {
					kind = apperror.KindBadRequest
				}
				return ActionExecutionResult{}, apperror.New(kind, code, err, nil)
			}
		}
		var businessError *runtimeext.BusinessError
		if errors.As(err, &businessError) && businessError.Valid() {
			kind := businessErrorKind(businessError.Class, businessError.Code)
			return ActionExecutionResult{}, apperror.FromError(kind, businessError)
		}
		return ActionExecutionResult{}, apperror.New(apperror.KindInternal, "backend.action.handler_failed", err, map[string]string{"action": action.Key})
	}
	if session.claim.err != nil {
		return ActionExecutionResult{}, session.claim.err
	}
	if session.claim.grant != nil && !session.claim.called {
		return ActionExecutionResult{}, apperror.New(apperror.KindConflict, "backend.claim.required", nil, nil)
	}
	if session.ledgerErr != nil {
		return ActionExecutionResult{}, session.ledgerErr
	}
	output, err := decodeBusinessHandlerOutput(rawOutput)
	if err != nil {
		return ActionExecutionResult{}, apperror.New(apperror.KindInternal, "backend.action.handler_output_invalid", err, map[string]string{"action": action.Key})
	}
	if err := session.validateCapabilityCompletion(output); err != nil {
		return ActionExecutionResult{}, err
	}
	commits, err := session.canonicalCommits()
	if err != nil {
		return ActionExecutionResult{}, err
	}
	commits, err = session.timerCommits(ctx, commits)
	if err != nil {
		return ActionExecutionResult{}, err
	}
	if session.ledgerReplayed && (len(session.ledgerStaged) > 0 || len(commits) > 0) {
		return ActionExecutionResult{}, apperror.New(apperror.KindConflict, "backend.ledger.replay_with_mutations", nil, nil)
	}
	if invocation.RecordID != "" {
		record, resolveErr := session.resolveInvocationRecord(ctx, action.ObjectKey, invocation.RecordID)
		if resolveErr != nil {
			return ActionExecutionResult{}, resolveErr
		}
		result := actionmodel.ActionResult{
			ActionKey: action.Key, ObjectKey: action.ObjectKey, RecordID: record.RecordID,
			Message: "backend.action.executed", Record: record, Output: output,
			CreatedRecords: session.created, UpdatedRecords: session.updated, DeletedRecords: session.deleted, RestoredRecords: session.restored,
		}
		return ActionExecutionResult{Record: &result, DisplayRead: session.displayRead, LedgerAccessed: session.ledgerAccessed, Commits: commits, PostCommit: session.postCommit}, nil
	}
	result := actionmodel.ActionObjectResult{
		ActionKey: action.Key, ObjectKey: action.ObjectKey, Status: "success", Message: "backend.action.executed", Output: output,
		CreatedRecords: session.created, UpdatedRecords: session.updated, DeletedRecords: session.deleted, RestoredRecords: session.restored,
	}
	return ActionExecutionResult{Object: &result, DisplayRead: session.displayRead, LedgerAccessed: session.ledgerAccessed, Commits: commits, PostCommit: session.postCommit}, nil
}

func businessErrorKind(class, code string) apperror.ErrorKind {
	switch strings.TrimSpace(code) {
	case runtimeext.ErrorCodeRecordNotFound:
		return apperror.KindNotFound
	case runtimeext.ErrorCodeActionExecutionIdentityInvalid, runtimeext.ErrorCodeActionOutputInvalid, "backend.generated.action_output_invalid":
		return apperror.KindInternal
	}
	switch strings.TrimSpace(class) {
	case runtimeext.BusinessErrorForbidden:
		return apperror.KindForbidden
	case runtimeext.BusinessErrorNotFound:
		return apperror.KindNotFound
	case runtimeext.BusinessErrorConflict:
		return apperror.KindConflict
	case runtimeext.BusinessErrorRateLimited:
		return apperror.KindRateLimited
	case runtimeext.BusinessErrorUnavailable:
		return apperror.KindUnavailable
	case runtimeext.BusinessErrorInternal:
		return apperror.KindInternal
	default:
		return apperror.KindBadRequest
	}
}

func invokeBusinessHandler(
	ctx context.Context,
	handler runtimeext.BusinessHandler,
	execution runtimeext.ActionExecution,
	nativeInput any,
	action definitionmodel.ActionSchema,
	payload map[string]any,
) (json.RawMessage, error) {
	if nativeInput != nil {
		if native, ok := handler.(runtimeext.NativeBusinessHandler); ok {
			output, accepted, err := native.InvokeNative(ctx, execution, nativeInput)
			if accepted || err != nil {
				return output, err
			}
		}
	}
	rawInput, err := json.Marshal(businessHandlerInput(action, payload))
	if err != nil {
		return nil, apperror.New(apperror.KindBadRequest, "backend.action.payload_invalid", err, nil)
	}
	return handler.Invoke(ctx, execution, rawInput)
}

type businessActionExecution struct {
	timer                          timerExecution
	claim                          claimExecution
	businessNumber                 businessNumberExecution
	displayRead                    bool
	ledgerStaged                   map[string]bool
	ledgerReplayed                 bool
	ledgerErr                      error
	ledgerAccessed                 bool
	dependencies                   BusinessHandlerExecutionDependencies
	identity                       runtimeext.ExecutionIdentity
	applicationTimeZone            string
	principal                      runtimeext.Principal
	tenant                         runtimeext.Tenant
	invocation                     actionmodel.ActionInvocation
	action                         definitionmodel.ActionSchema
	unitOfWork                     *actionUnitOfWork
	connectorGrants                []runtimeext.ActionConnectorCapability
	notificationGrants             []string
	fileGrants                     []string
	objectGrants                   []runtimeext.ActionObjectCapability
	aggregateGrants                []runtimeext.CrossTenantAggregateCapability
	targetGrant                    *runtimeext.ActionTargetOrganizationCapability
	organizationUnitGrant          *runtimeext.OrganizationUnitDeliveryCapability
	identityGrant                  *runtimeext.IdentityHandlerDeliveryCapability
	accountErasureGrant            *runtimeext.AccountErasureCapability
	accountErasureCalls            int
	accountErasureOK               bool
	organizationUnitCatalogGrant   *runtimeext.OrganizationUnitCatalogCapability
	tenantUsageGrant               *runtimeext.TenantIdentityUsageCapability
	workflowGrants                 []runtimeext.WorkflowGrant
	workflowStarts                 []transactionmodel.WorkflowStartCommit
	workflowWithdrawals            []transactionmodel.WorkflowWithdrawalCommit
	requestIdentity                identitysdk.RequestIdentity
	targetOrganization             runtimeext.TargetOrganization
	targetResolved                 bool
	organizationUnitTargetID       string
	organizationUnitRequest        *runtimeext.OrganizationUnitDeliveryRequest
	organizationUnitResolve        *runtimeext.OrganizationUnitResolveRequest
	organizationUnitResult         runtimeext.OrganizationUnitDeliveryResult
	organizationUnitMutation       *runtimeext.OrganizationUnitMutationRequest
	organizationUnitMutationResult runtimeext.OrganizationUnitDeliveryResult
	mutationPrincipal              *principalmodel.Principal
	organizationUnitCatalogClaims  map[string]string
	identityDeliveryCalls          int
	identityDeliveryOK             bool
	boundIdentityCalls             int
	initialCredential              *identitysdk.HandlerInitialCredential
	plans                          []transactionmodel.MutationPlan
	setCommits                     []transactionmodel.RecordMutationCommit
	businessJobCommits             []transactionmodel.RecordMutationCommit
	intents                        []runtimeext.DurableIntent
	resourceLinks                  []stagedLink
	notifications                  []notificationmodel.NotificationEvent
	mutatedRecords                 map[string]recordmodel.Record
	observedRecords                map[string]recordmodel.Record
	created                        []actionmodel.ActionObjectRecordRef
	updated                        []actionmodel.ActionObjectRecordRef
	deleted                        []actionmodel.ActionObjectRecordRef
	restored                       []actionmodel.ActionObjectRecordRef
}

var _ runtimeext.ActionExecution = (*businessActionExecution)(nil)
var _ runtimeext.ConnectionAccountWriteExecution = (*businessActionExecution)(nil)
var _ runtimeext.FileDownloadExecution = (*businessActionExecution)(nil)
var _ runtimeext.RecordNotificationRecipientExecution = (*businessActionExecution)(nil)
var _ runtimeext.CrossTenantAggregateExecution = (*businessActionExecution)(nil)
var _ runtimeext.TargetOrganizationExecution = (*businessActionExecution)(nil)
var _ runtimeext.OrganizationUnitDeliveryExecution = (*businessActionExecution)(nil)
var _ runtimeext.IdentityHandlerDeliveryExecution = (*businessActionExecution)(nil)
var _ runtimeext.AccountErasureExecution = (*businessActionExecution)(nil)
var _ runtimeext.OrganizationUnitCatalogExecution = (*businessActionExecution)(nil)
var _ runtimeext.TenantIdentityUsageExecution = (*businessActionExecution)(nil)
var _ runtimeext.ConditionalUpdateManyExecution = (*businessActionExecution)(nil)
var _ runtimeext.BusinessResourceExecution = (*businessActionExecution)(nil)

type businessNumberExecution struct {
	grant  *runtimeext.BusinessNumberCapability
	called bool
}

func cloneBusinessNumberCapability(value *runtimeext.BusinessNumberCapability) *runtimeext.BusinessNumberCapability {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func (e *businessActionExecution) Identity() runtimeext.ExecutionIdentity { return e.identity }
func (e *businessActionExecution) Principal() runtimeext.Principal {
	return cloneRuntimeextPrincipal(e.principal)
}
func (e *businessActionExecution) Tenant() runtimeext.Tenant { return e.tenant }
func (e *businessActionExecution) BusinessResource() runtimeext.BusinessResource {
	return runtimeext.BusinessResource{
		RuntimeID: e.dependencies.RuntimeInstanceID, TenantID: e.tenant.ID,
		ApplicationID: e.dependencies.ApplicationKey, ActorID: e.principal.UserID,
		RoleKey: e.principal.RoleKey, ObjectKey: e.invocation.ObjectKey, RecordID: e.invocation.RecordID,
	}
}
func (e *businessActionExecution) mutatedRecord(objectKey, recordID string) (recordmodel.Record, bool) {
	record, ok := e.mutatedRecords[strings.TrimSpace(objectKey)+"\x00"+strings.TrimSpace(recordID)]
	return record, ok
}

func (e *businessActionExecution) observeRecord(objectKey string, record recordmodel.Record) {
	if e.observedRecords == nil {
		e.observedRecords = map[string]recordmodel.Record{}
	}
	e.observedRecords[strings.TrimSpace(objectKey)+"\x00"+strings.TrimSpace(record.RecordID)] = record
}

func (e *businessActionExecution) QueryRecords(ctx context.Context, query runtimeext.RecordQuery) (runtimeext.RecordQueryResult, error) {
	if !query.Valid() {
		return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindBadRequest, "backend.action.query_invalid", nil, nil)
	}
	if !e.timerAllowsRecord(query.ObjectKey, query.RecordID) || !e.allowsQuery(query) {
		return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindForbidden, "backend.action.effect_authority_denied", nil, map[string]string{"object": query.ObjectKey})
	}
	authorizationPrincipal := actionReadEffectAuthorizationPrincipal(e.invocation.Principal, e.action.EffectSet, e.action, query.ObjectKey, e.dependencies.ObjectForKey)
	ownerOrganizationID := ""
	if query.OrganizationUnit != nil {
		var err error
		ownerOrganizationID, err = e.authorizeOrganizationUnitRecordQuery(*query.OrganizationUnit)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
	}
	if query.Operation == runtimeext.QueryGetForUpdate {
		var err error
		ctx, err = e.unitOfWork.beginWriting(ctx)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
	} else {
		ctx = e.unitOfWork.executionContext(ctx)
	}
	switch query.Operation {
	case runtimeext.QueryGet:
		if query.Display != nil {
			if e.dependencies.GetDisplayRecord == nil {
				return runtimeext.RecordQueryResult{}, missingExecutorPort("get_display_record")
			}
			if _, found := e.stagedCreatedRecord(query.ObjectKey, query.RecordID); found {
				return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindConflict, "backend.record.display_not_committed", nil, nil)
			}
			record, err := e.dependencies.GetDisplayRecord(ctx, query.ObjectKey, query.RecordID, query.Display.Locale, query.Display.FallbackLocale, e.invocation.Principal)
			if err != nil {
				return runtimeext.RecordQueryResult{}, err
			}
			e.displayRead = true
			return runtimeext.RecordQueryResult{Records: []runtimeext.Record{toRuntimeextRecord(query.ObjectKey, record)}, Exists: true, Count: 1}, nil
		}
		// A create is only a canonical plan until the outer Action Unit of Work
		// commits. Let the same Handler read that exact staged record without
		// falling through to the physical repository, which cannot observe it yet.
		if record, found := e.stagedCreatedRecord(query.ObjectKey, query.RecordID); found {
			e.observeRecord(query.ObjectKey, record)
			return runtimeext.RecordQueryResult{Records: []runtimeext.Record{toRuntimeextRecord(query.ObjectKey, record)}, Exists: true, Count: 1}, nil
		}
		if e.dependencies.GetRecord == nil {
			return runtimeext.RecordQueryResult{}, missingExecutorPort("get_record")
		}
		record, err := e.dependencies.GetRecord(ctx, query.ObjectKey, query.RecordID, authorizationPrincipal)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
		e.observeRecord(query.ObjectKey, record)
		return runtimeext.RecordQueryResult{Records: []runtimeext.Record{toRuntimeextRecord(query.ObjectKey, record)}, Exists: true, Count: 1}, nil
	case runtimeext.QueryGetForUpdate:
		if e.dependencies.GetRecordForUpdate == nil {
			return runtimeext.RecordQueryResult{}, missingExecutorPort("get_record_for_update")
		}
		record, err := e.dependencies.GetRecordForUpdate(ctx, query.ObjectKey, query.RecordID, authorizationPrincipal)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
		e.observeRecord(query.ObjectKey, record)
		return runtimeext.RecordQueryResult{Records: []runtimeext.Record{toRuntimeextRecord(query.ObjectKey, record)}, Exists: true, Count: 1}, nil
	default:
		list := e.dependencies.ListRecords
		if query.Display != nil {
			list = e.dependencies.ListDisplayRecords
			authorizationPrincipal = e.invocation.Principal
			e.displayRead = true
		}
		if list == nil {
			return runtimeext.RecordQueryResult{}, missingExecutorPort("list_records")
		}
		filterExpression, err := actionRecordFilterExpression(query.Filters)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
		pageSize := query.Limit
		if pageSize <= 0 {
			pageSize = 100
		}
		if query.Operation == runtimeext.QueryExists || query.Operation == runtimeext.QueryCount {
			pageSize = 1
		}
		sorts := make([]recordmodel.RecordSortRule, 0, len(query.Sorts))
		for _, sort := range query.Sorts {
			field, direction := strings.TrimSpace(sort.Field), strings.ToLower(strings.TrimSpace(sort.Direction))
			if field == "" || (direction != "asc" && direction != "desc") {
				return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindBadRequest, "backend.action.query_sort_invalid", nil, map[string]string{"field": field, "direction": direction})
			}
			sorts = append(sorts, recordmodel.RecordSortRule{Field: field, Direction: direction})
		}
		projection := make([]string, 0, len(query.Projection))
		for _, raw := range query.Projection {
			field := strings.TrimSpace(raw)
			if field == "" {
				return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindBadRequest, "backend.action.query_projection_invalid", nil, nil)
			}
			projection = append(projection, field)
		}
		pagination := recordmodel.CursorPage(strings.TrimSpace(query.Cursor), pageSize, false)
		if query.Operation == runtimeext.QueryCount {
			pagination = recordmodel.OffsetPage(1, pageSize)
		}
		input := recordmodel.RecordListQuery{Pagination: pagination, FilterExpression: filterExpression, Sort: sorts, SelectFields: projection, OwnerOrganizationScopeID: ownerOrganizationID}
		if query.Display != nil {
			input.Locale, input.FallbackLocale = query.Display.Locale, query.Display.FallbackLocale
		}
		page, err := list(ctx, query.ObjectKey, input, authorizationPrincipal)
		if err != nil {
			return runtimeext.RecordQueryResult{}, err
		}
		result := runtimeext.RecordQueryResult{Exists: len(page.Items) > 0, Count: int64(page.Total), NextCursor: page.NextCursor}
		if query.Operation == runtimeext.QueryList {
			result.Records = make([]runtimeext.Record, 0, len(page.Items))
			for _, record := range page.Items {
				if ownerOrganizationID != "" && strings.TrimSpace(record.OwnerOrgID) != ownerOrganizationID {
					return runtimeext.RecordQueryResult{}, apperror.New(apperror.KindInternal, "backend.action.organization_unit_record_scope_violation", nil, map[string]string{"object": query.ObjectKey})
				}
				if query.Display == nil {
					e.observeRecord(query.ObjectKey, record)
				}
				result.Records = append(result.Records, toRuntimeextRecord(query.ObjectKey, record))
			}
		}
		return result, nil
	}
}

func (e *businessActionExecution) stagedCreatedRecord(objectKey, recordID string) (recordmodel.Record, bool) {
	if e == nil {
		return recordmodel.Record{}, false
	}
	objectKey, recordID = strings.TrimSpace(objectKey), strings.TrimSpace(recordID)
	for _, ref := range e.created {
		if strings.TrimSpace(ref.ObjectKey) == objectKey && strings.TrimSpace(ref.RecordID) == recordID {
			return e.mutatedRecord(objectKey, recordID)
		}
	}
	return recordmodel.Record{}, false
}

func (e *businessActionExecution) authorizeOrganizationUnitRecordQuery(item runtimeext.OrganizationUnitCatalogItem) (string, error) {
	if e == nil || e.organizationUnitCatalogGrant == nil {
		return "", apperror.New(apperror.KindForbidden, "backend.action.organization_unit_record_lookup_grant_denied", nil, nil)
	}
	organizationID, claim, valid := runtimeext.ResolveOrganizationUnitCatalogItem(item)
	if !valid || e.organizationUnitCatalogClaims == nil || e.organizationUnitCatalogClaims[claim] != organizationID {
		return "", apperror.New(apperror.KindForbidden, "backend.action.organization_unit_record_reference_denied", nil, nil)
	}
	return organizationID, nil
}

func actionRecordFilterExpression(filters []runtimeext.Filter) (*recordmodel.RecordFilterExpression, error) {
	if len(filters) == 0 {
		return nil, nil
	}
	children := make([]recordmodel.RecordFilterExpression, 0, len(filters))
	for _, filter := range filters {
		expression, err := actionRecordFilterNode(filter)
		if err != nil {
			return nil, err
		}
		children = append(children, expression)
	}
	if len(children) == 1 {
		return &children[0], nil
	}
	return &recordmodel.RecordFilterExpression{Operator: "and", Children: children}, nil
}

func actionRecordFilterNode(filter runtimeext.Filter) (recordmodel.RecordFilterExpression, error) {
	field := strings.TrimSpace(filter.Field)
	operator := strings.ToLower(strings.TrimSpace(filter.Operator))
	if operator == "" {
		operator = "eq"
	}
	expression := recordmodel.RecordFilterExpression{Operator: operator}
	switch operator {
	case "and", "or":
		if field != "" || filter.Value != nil || len(filter.Values) != 0 || len(filter.Children) < 2 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
	case "not":
		if field != "" || filter.Value != nil || len(filter.Values) != 0 || len(filter.Children) != 1 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
	case "eq", "ne", "gt", "gte", "lt", "lte":
		if field == "" || filter.Value == nil || len(filter.Values) != 0 || len(filter.Children) != 0 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
		expression.Field, expression.Value = field, filter.Value
	case "contains":
		value, ok := filter.Value.(string)
		if !ok || field == "" || len(filter.Values) != 0 || len(filter.Children) != 0 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
		expression.Field, expression.Value = field, value
	case "in", "not_in":
		if field == "" || filter.Value != nil || len(filter.Values) == 0 || len(filter.Children) != 0 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
		expression.Field, expression.Values = field, append([]any(nil), filter.Values...)
	case "is_null", "is_not_null":
		if field == "" || filter.Value != nil || len(filter.Values) != 0 || len(filter.Children) != 0 {
			return recordmodel.RecordFilterExpression{}, actionQueryFilterInvalid(field, operator)
		}
		expression.Field = field
	default:
		return recordmodel.RecordFilterExpression{}, apperror.New(apperror.KindBadRequest, "backend.action.query_operator_unsupported", nil, map[string]string{"operator": operator})
	}
	for _, child := range filter.Children {
		converted, err := actionRecordFilterNode(child)
		if err != nil {
			return recordmodel.RecordFilterExpression{}, err
		}
		expression.Children = append(expression.Children, converted)
	}
	return expression, nil
}

func actionQueryFilterInvalid(field, operator string) error {
	return apperror.New(apperror.KindBadRequest, "backend.action.query_filter_invalid", nil, map[string]string{"field": field, "operator": operator})
}

// An object effect defines the direction and field scope. Only the
// registered handler descriptor grants a specific operation on that object.
func (e *businessActionExecution) hasObjectOperation(objectKey, operation string) bool {
	for _, capability := range e.objectGrants {
		if strings.TrimSpace(capability.ObjectKey) != strings.TrimSpace(objectKey) {
			continue
		}
		for _, granted := range capability.Operations {
			if strings.TrimSpace(granted) == operation {
				return true
			}
		}
	}
	return false
}

func (e *businessActionExecution) allowsQuery(query runtimeext.RecordQuery) bool {
	if !actionEffectAllows(e.action.EffectSet, query.ObjectKey, false) {
		return false
	}
	if e.hasObjectOperation(query.ObjectKey, string(query.Operation)) {
		return true
	}
	// An optional lookup uses the same single-record read as Get.
	return query.Operation == runtimeext.QueryGet && e.hasObjectOperation(query.ObjectKey, runtimeext.ObjectCapabilityOptional)
}

func actionEffectAllows(set *definitionmodel.ActionEffectSet, objectKey string, write bool) bool {
	if set == nil {
		return false
	}
	effects := set.Read
	if write {
		effects = set.Write
	}
	for _, effect := range effects {
		if strings.TrimSpace(effect.ObjectKey) == strings.TrimSpace(objectKey) {
			return true
		}
	}
	return false
}

func actionEffectAuthority(set *definitionmodel.ActionEffectSet) map[string][]string {
	result := map[string][]string{}
	if set == nil {
		return result
	}
	for _, effect := range set.Write {
		fields := append([]string(nil), effect.Fields...)
		if len(fields) == 0 {
			// An operation-level capability without a narrower compiler-owned
			// field list authorizes the operation's policy-validated fields.
			fields = []string{"*"}
		}
		result[strings.TrimSpace(effect.ObjectKey)] = fields
	}
	return result
}

func actionReadEffectAuthority(set *definitionmodel.ActionEffectSet) map[string]bool {
	result := map[string]bool{}
	if set == nil {
		return result
	}
	for _, effect := range set.Read {
		if objectKey := strings.TrimSpace(effect.ObjectKey); objectKey != "" {
			result[objectKey] = true
		}
	}
	return result
}

func toRuntimeextPrincipal(principal principalmodel.Principal) runtimeext.Principal {
	result := runtimeext.Principal{UserID: principal.UserID, RoleKey: principal.RoleKey, OrgID: principal.OrgID, RequestID: principal.RequestID, CausationID: principal.CausationID, AuthorizationRevision: principal.EffectiveAuthorizationRevision(), AuthenticatedProvider: principal.AuthenticatedProvider, ProviderSubject: principal.ProviderSubject, Known: principal.Known}
	if principal.ActiveBusinessProfile != nil {
		result.ActiveBusinessProfile = &runtimeext.BusinessProfileReference{
			BindingKey: principal.ActiveBusinessProfile.BindingKey,
			ObjectKey:  principal.ActiveBusinessProfile.ObjectKey,
			RecordID:   principal.ActiveBusinessProfile.RecordID,
		}
	}
	return result
}

func cloneRuntimeextPrincipal(principal runtimeext.Principal) runtimeext.Principal {
	result := principal
	if principal.ActiveBusinessProfile != nil {
		profile := *principal.ActiveBusinessProfile
		result.ActiveBusinessProfile = &profile
	}
	return result
}

func toRuntimeextRecord(objectKey string, record recordmodel.Record) runtimeext.Record {
	result := runtimeext.Record{ID: record.RecordID, ObjectKey: objectKey, Fields: actionCloneMap(record.Data), UpdatedAt: record.UpdatedAt}
	if record.Localization != nil {
		result.LocaleSources = maps.Clone(record.Localization.FieldSources)
	}
	if record.ID > 0 {
		result.Cursor = strconv.FormatInt(record.ID, 10)
	}
	return result
}

func cloneWorkflowGrants(grants []runtimeext.WorkflowGrant) []runtimeext.WorkflowGrant {
	cloned := make([]runtimeext.WorkflowGrant, 0, len(grants))
	for _, grant := range grants {
		cloned = append(cloned, runtimeext.WorkflowGrant{Key: grant.Key, Operations: append([]string(nil), grant.Operations...)})
	}
	return cloned
}

func missingExecutorPort(operation string) error {
	return apperror.New(apperror.KindInternal, "backend.internal", nil, map[string]string{"operation": operation})
}

func actionOwnerResolutionError(entry ActionCatalogEntry) error {
	return apperror.New(apperror.KindInternal, "backend.action.owner_unresolved", entry.ResolutionError, map[string]string{"action": entry.Definition.Key, "detail": fmt.Sprint(entry.ResolutionError)})
}
