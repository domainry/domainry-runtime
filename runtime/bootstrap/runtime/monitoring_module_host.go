package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	auditcontract "github.com/domainry/domainry-audit-sdk/contract"
	"github.com/domainry/domainry-foundation/apperror"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-monitoring-sdk/modulehost"
	operationsapplication "github.com/domainry/domainry-runtime/runtime/application/operations"
	operationsprojection "github.com/domainry/domainry-runtime/runtime/domain/operations/projection"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
)

const runtimeMonitoringOwner = "runtime"

type monitoringModuleHost struct {
	identity         monitoringcontract.Identity
	providers        []modulehost.Provider
	detailResolvers  map[string]modulehost.TraceDetailResolver
	controlExecutors map[string]modulehost.ControlExecutor
	controlVerifiers map[string]modulehost.ControlVerifier
	operations       *operationsapplication.OperationsApplicationService
	audit            auditcontract.Appender
}

// monitoringProviderBinding avoids a Descriptor method collision between a
// module SDK Binding and Monitoring's Provider contract. Every embedded
// module exposes its source-owned provider through this narrow bridge; Runtime
// only owns registration and never reaches into module implementation state.
type monitoringProviderBinding interface {
	MonitoringProvider() modulehost.Provider
}

type monitoringControlExecutorBinding interface {
	MonitoringControlExecutor() modulehost.ControlExecutor
}

func monitoringProvidersFrom(bindings ...any) []modulehost.Provider {
	providers := make([]modulehost.Provider, 0, len(bindings))
	for _, binding := range bindings {
		providerBinding, available := binding.(monitoringProviderBinding)
		if !available {
			continue
		}
		if provider := providerBinding.MonitoringProvider(); provider != nil {
			providers = append(providers, provider)
		}
	}
	return providers
}

func monitoringControlExecutorsFrom(bindings ...any) (map[string]modulehost.ControlExecutor, map[string]modulehost.ControlVerifier, error) {
	executors := make(map[string]modulehost.ControlExecutor)
	verifiers := make(map[string]modulehost.ControlVerifier)
	for _, binding := range bindings {
		providerBinding, hasProvider := binding.(monitoringProviderBinding)
		executorBinding, hasExecutor := binding.(monitoringControlExecutorBinding)
		if !hasExecutor {
			continue
		}
		if !hasProvider {
			return nil, nil, fmt.Errorf("Monitoring control executor has no source-owned provider")
		}
		provider, executor := providerBinding.MonitoringProvider(), executorBinding.MonitoringControlExecutor()
		if provider == nil || executor == nil {
			return nil, nil, fmt.Errorf("Monitoring control executor bridge is incomplete")
		}
		verifier, hasVerifier := provider.(modulehost.ControlVerifier)
		if !hasVerifier || verifier == nil {
			return nil, nil, fmt.Errorf("Monitoring control executor has no source-owned verifier")
		}
		owner := strings.TrimSpace(provider.Descriptor().Owner)
		if owner == "" || provider.Descriptor().Validate() != nil {
			return nil, nil, fmt.Errorf("Monitoring control executor Owner is invalid")
		}
		if _, duplicated := executors[owner]; duplicated {
			return nil, nil, fmt.Errorf("Monitoring control executor Owner %q is duplicated", owner)
		}
		executors[owner] = executor
		verifiers[owner] = verifier
	}
	return executors, verifiers, nil
}

func newMonitoringModuleHost(sources *runtimeMonitoringSources, projectKey, schemaVersion string, audit auditcontract.Appender, providers ...modulehost.Provider) monitoringModuleHost {
	host, err := newMonitoringModuleHostWithResolvers(sources, projectKey, schemaVersion, audit, nil, providers...)
	if err != nil {
		panic(err)
	}
	return host
}

func (host monitoringModuleHost) withControlExecution(operations *operationsapplication.OperationsApplicationService, executors map[string]modulehost.ControlExecutor, verifiers map[string]modulehost.ControlVerifier) monitoringModuleHost {
	host.operations = operations
	host.controlExecutors = make(map[string]modulehost.ControlExecutor, len(executors))
	host.controlVerifiers = make(map[string]modulehost.ControlVerifier, len(verifiers))
	for owner, executor := range executors {
		host.controlExecutors[owner] = executor
	}
	for owner, verifier := range verifiers {
		host.controlVerifiers[owner] = verifier
	}
	return host
}

func newMonitoringModuleHostWithResolvers(sources *runtimeMonitoringSources, projectKey, schemaVersion string, audit auditcontract.Appender, resolvers map[string]modulehost.TraceDetailResolver, providers ...modulehost.Provider) (monitoringModuleHost, error) {
	registered := make([]modulehost.Provider, 0, len(providers)+1)
	registered = append(registered, newRuntimeMonitoringProvider(sources))
	registered = append(registered, providers...)
	ownerResolvers := make(map[string]modulehost.TraceDetailResolver, len(resolvers))
	for owner, resolver := range resolvers {
		owner = strings.TrimSpace(owner)
		descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{Owner: owner, Module: owner, Service: "domainry-runtime", Topology: "module", FreshnessSeconds: 60})
		if resolver == nil || descriptor.Validate() != nil {
			return monitoringModuleHost{}, fmt.Errorf("Monitoring external trace detail resolver %q is invalid", owner)
		}
		for _, provider := range registered {
			if provider != nil && provider.Descriptor().Owner == owner {
				return monitoringModuleHost{}, fmt.Errorf("Monitoring external trace detail resolver %q shadows a local Owner", owner)
			}
		}
		ownerResolvers[owner] = resolver
	}
	return monitoringModuleHost{
		identity:  monitoringcontract.Identity{ServiceName: "domainry-runtime", TemplateID: projectKey, TemplateVersion: schemaVersion},
		providers: registered, detailResolvers: ownerResolvers, audit: audit,
	}, nil
}

func (host monitoringModuleHost) Identity() monitoringcontract.Identity { return host.identity }

func (host monitoringModuleHost) Providers() []modulehost.Provider {
	return append([]modulehost.Provider(nil), host.providers...)
}

// ResolveTraceDetail preserves the source-ownership boundary: Runtime routes a
// bounded selector to the matching Owner, validates the Owner-redacted
// response, then durably records the view before returning any content.
func (host monitoringModuleHost) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	var owner modulehost.Provider
	for _, provider := range host.providers {
		if provider != nil && provider.Descriptor().Owner == request.Owner {
			owner = provider
			break
		}
	}
	var resolver modulehost.TraceDetailResolver
	if owner != nil {
		resolver, _ = owner.(modulehost.TraceDetailResolver)
		if resolver == nil {
			return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
		}
	} else {
		resolver = host.detailResolvers[request.Owner]
		if resolver == nil {
			return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorNotFound, nil)
		}
	}
	detail, err := safelyResolveTraceDetail(ctx, resolver, request, principal)
	if err != nil {
		var typed *monitoringcontract.TraceDetailError
		if errors.As(err, &typed) {
			return monitoringcontract.TraceDetail{}, err
		}
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	if host.audit == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorAuditUnavailable, nil)
	}
	auditContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := host.audit.Append(auditContext, traceDetailAuditRequest(request, principal)); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorAuditUnavailable, err)
	}
	return detail, nil
}

// ExecuteControl preserves all three recovery boundaries: the Monitoring HTTP
// adapter has already enforced both exact permissions with DataScopeAll;
// Runtime rechecks the source declaration and the current authenticated
// Principal, persists a semantic idempotency receipt, and writes requested and
// terminal Audit events around the source-owned application callback.
func (host monitoringModuleHost) ExecuteControl(ctx context.Context, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string) (monitoringcontract.ControlReceipt, error) {
	if err := request.Validate(); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, err)
	}
	if err := monitoringcontract.ValidateControlIdempotencyKey(idempotencyKey); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	}
	if host.operations == nil || host.audit == nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorAuditUnavailable, nil)
	}
	executor := host.controlExecutors[request.Owner]
	verifier := host.controlVerifiers[request.Owner]
	provider := host.provider(request.Owner)
	if provider == nil || executor == nil || verifier == nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorNotFound, nil)
	}
	control, err := currentControl(ctx, provider, request.Control)
	if err != nil {
		return monitoringcontract.ControlReceipt{}, err
	}
	definition, found := operationsprojection.OperationsDefinition(request.Control)
	if !found || definition.Owner != request.Owner || definition.ResourceType != request.ResourceType || definition.ActionKey != control.Permission {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, errors.New("Monitoring control declaration does not match Runtime Operations"))
	}
	identityPrincipal, ok := identitysdk.PrincipalFromContext(ctx)
	if !ok || !identityPrincipal.Known || strings.TrimSpace(identityPrincipal.WorkspaceID) != principal.WorkspaceID || strings.TrimSpace(identityPrincipal.UserID) != principal.SubjectID ||
		(principal.AuthorizationRevision != "" && strings.TrimSpace(identityPrincipal.AuthorizationRevision) != principal.AuthorizationRevision) {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, nil)
	}
	if err := host.appendControlAudit(ctx, controlAuditRequest("monitoring.control.requested", request, principal, idempotencyKey, "", false)); err != nil {
		return monitoringcontract.ControlReceipt{}, err
	}
	runtimePrincipal := principalmodel.NewPrincipalFromIdentity(identityPrincipal, principal.RequestID)
	ownerExecute := func(ownerContext context.Context) (any, error) {
		return executor.ExecuteControl(ownerContext, request, principal, idempotencyKey)
	}
	result, err := host.operations.ExecuteOwnerOperation(ctx, operationsapplication.OperationsOwnerExecutionRequest{
		Kind: request.Control, ResourceType: request.ResourceType, ResourceID: request.ResourceID,
		Reason: request.Reason, Reference: request.Reference, Key: idempotencyKey,
		Payload: map[string]any{"expected_revision": request.ExpectedRevision},
		ReplayReadiness: func(replayContext context.Context, _ any) error {
			// The Owner receives the same key. Its own application idempotency
			// returns the existing result while rechecking current authorization
			// and resource readiness; no mutation is repeated.
			_, replayErr := executor.ExecuteControl(replayContext, request, principal, idempotencyKey)
			return replayErr
		},
	}, runtimePrincipal, ownerExecute)
	if err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringControlError(err)
	}
	var receipt monitoringcontract.ControlReceipt
	if err := json.Unmarshal(result.Receipt.Result, &receipt); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	receipt.OperationID = result.Receipt.Command.OperationID
	receipt.Replayed = result.Replayed
	if result.Receipt.Command.FinishedAt != nil {
		receipt.ExecutedAt = result.Receipt.Command.FinishedAt.UTC()
	}
	receipt.Verification = nil
	if err := receipt.ValidateExecutionFor(request); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	if err := host.appendControlAudit(ctx, controlAuditRequest("monitoring.control.executed", request, principal, idempotencyKey, receipt.OperationID, receipt.Replayed)); err != nil {
		return monitoringcontract.ControlReceipt{}, err
	}
	verification, err := safelyVerifyControl(ctx, verifier, request, principal, idempotencyKey, receipt)
	if err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringControlError(err)
	}
	if err := verification.Validate(); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	receipt.Verification = &verification
	if err := receipt.ValidateFor(request); err != nil {
		return monitoringcontract.ControlReceipt{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	if err := host.appendControlAudit(ctx, controlVerificationAuditRequest(request, principal, idempotencyKey, receipt)); err != nil {
		return monitoringcontract.ControlReceipt{}, err
	}
	return receipt, nil
}

func (host monitoringModuleHost) provider(owner string) modulehost.Provider {
	for _, provider := range host.providers {
		if provider != nil && provider.Descriptor().Owner == owner {
			return provider
		}
	}
	return nil
}

func currentControl(ctx context.Context, provider modulehost.Provider, key string) (monitoringcontract.ControlDescriptor, error) {
	observation, err := provider.Observe(ctx)
	if err != nil {
		return monitoringcontract.ControlDescriptor{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
	observation = observation.Normalize()
	if observation.Descriptor.Owner != provider.Descriptor().Owner || observation.Descriptor.SchemaHash != provider.Descriptor().SchemaHash || observation.Validate() != nil {
		return monitoringcontract.ControlDescriptor{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, errors.New("Monitoring Owner observation is invalid"))
	}
	for _, control := range observation.Controls {
		if control.Key == key {
			return control, nil
		}
	}
	return monitoringcontract.ControlDescriptor{}, monitoringcontract.NewControlError(monitoringcontract.ControlErrorNotFound, nil)
}

func (host monitoringModuleHost) appendControlAudit(ctx context.Context, request auditcontract.AppendRequest) error {
	auditContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if _, err := host.audit.Append(auditContext, request); err != nil {
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorAuditUnavailable, err)
	}
	return nil
}

func controlAuditRequest(event string, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey, operationID string, replayed bool) auditcontract.AppendRequest {
	revision := any(nil)
	if request.ExpectedRevision != nil {
		revision = *request.ExpectedRevision
	}
	metadata := map[string]any{
		"owner": request.Owner, "control": request.Control, "resource_type": request.ResourceType,
		"expected_revision": revision, "replayed_operation": replayed,
	}
	summary := "Requested source-owned Monitoring recovery control"
	if event == "monitoring.control.executed" {
		summary = "Executed source-owned Monitoring recovery control"
	}
	return auditcontract.AppendRequest{
		IdempotencyKey: controlAuditIdempotencyKey(event, request, principal, idempotencyKey, operationID), OperationID: operationID,
		CausationID: principal.RequestID, Family: auditcontract.EventFamilyRuntimeOperations, Event: event,
		ObjectKey: request.Control, RecordID: request.ResourceID,
		Actor: auditcontract.Actor{
			WorkspaceID: principal.WorkspaceID, SubjectID: principal.SubjectID, RoleKey: principal.RoleKey,
			Kind: "human", RequestID: principal.RequestID, AuthorizationRevision: principal.AuthorizationRevision,
		},
		Summary: summary, Metadata: metadata,
	}
}

func controlAuditIdempotencyKey(event string, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey, operationID string) string {
	payload, _ := json.Marshal(struct {
		Event          string                              `json:"event"`
		Request        monitoringcontract.ControlRequest   `json:"request"`
		Principal      monitoringcontract.ControlPrincipal `json:"principal"`
		IdempotencyKey string                              `json:"idempotency_key"`
		OperationID    string                              `json:"operation_id"`
	}{Event: event, Request: request, Principal: principal, IdempotencyKey: idempotencyKey, OperationID: operationID})
	digest := sha256.Sum256(payload)
	return "monitoring-control:" + hex.EncodeToString(digest[:])
}

func controlVerificationAuditRequest(request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string, receipt monitoringcontract.ControlReceipt) auditcontract.AppendRequest {
	verification := receipt.Verification
	revision := any(nil)
	if verification != nil && verification.Revision != nil {
		revision = *verification.Revision
	}
	metadata := map[string]any{
		"owner": request.Owner, "control": request.Control, "resource_type": request.ResourceType,
		"verification_status": verification.Status, "resource_state": verification.ResourceState,
		"revision": revision, "queue_key": verification.QueueKey, "queue_state": verification.QueueState,
	}
	return auditcontract.AppendRequest{
		IdempotencyKey: controlVerificationAuditIdempotencyKey(request, principal, idempotencyKey, receipt),
		OperationID:    receipt.OperationID, CausationID: receipt.OperationID,
		Family: auditcontract.EventFamilyRuntimeOperations, Event: "monitoring.control.verification_observed",
		ObjectKey: request.Control, RecordID: request.ResourceID,
		Actor: auditcontract.Actor{
			WorkspaceID: principal.WorkspaceID, SubjectID: principal.SubjectID, RoleKey: principal.RoleKey,
			Kind: "human", RequestID: receipt.OperationID, AuthorizationRevision: principal.AuthorizationRevision,
		},
		Summary: "Observed source-owned Monitoring recovery verification", Metadata: metadata,
	}
}

func controlVerificationAuditIdempotencyKey(request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string, receipt monitoringcontract.ControlReceipt) string {
	type evidence struct {
		Status, ResourceState, QueueKey, QueueState string
		Revision                                    *int64
	}
	verification := receipt.Verification
	value := evidence{}
	if verification != nil {
		value = evidence{Status: verification.Status, ResourceState: verification.ResourceState, QueueKey: verification.QueueKey, QueueState: verification.QueueState, Revision: verification.Revision}
	}
	payload, _ := json.Marshal(struct {
		Request        monitoringcontract.ControlRequest `json:"request"`
		WorkspaceID    string                            `json:"workspace_id"`
		SubjectID      string                            `json:"subject_id"`
		IdempotencyKey string                            `json:"idempotency_key"`
		OperationID    string                            `json:"operation_id"`
		Evidence       evidence                          `json:"evidence"`
	}{Request: request, WorkspaceID: principal.WorkspaceID, SubjectID: principal.SubjectID, IdempotencyKey: idempotencyKey, OperationID: receipt.OperationID, Evidence: value})
	digest := sha256.Sum256(payload)
	return "monitoring-control-verification:" + hex.EncodeToString(digest[:])
}

func monitoringControlError(err error) error {
	if typed := monitoringcontract.ControlErrorCodeOf(err); typed != monitoringcontract.ControlErrorUnavailable {
		return err
	}
	switch apperror.KindOf(err) {
	case apperror.KindBadRequest:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorInvalid, err)
	case apperror.KindForbidden:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorDenied, err)
	case apperror.KindNotFound:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorNotFound, err)
	case apperror.KindConflict:
		if apperror.CodeOf(err) == "backend.operations.in_progress" {
			return monitoringcontract.NewControlError(monitoringcontract.ControlErrorInProgress, err)
		}
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorConflict, err)
	default:
		return monitoringcontract.NewControlError(monitoringcontract.ControlErrorUnavailable, err)
	}
}

func safelyResolveTraceDetail(ctx context.Context, resolver modulehost.TraceDetailResolver, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (detail monitoringcontract.TraceDetail, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			detail = monitoringcontract.TraceDetail{}
			err = fmt.Errorf("Monitoring Owner trace detail resolver panicked")
		}
	}()
	return resolver.ResolveTraceDetail(ctx, request, principal)
}

func safelyVerifyControl(ctx context.Context, verifier modulehost.ControlVerifier, request monitoringcontract.ControlRequest, principal monitoringcontract.ControlPrincipal, idempotencyKey string, receipt monitoringcontract.ControlReceipt) (verification monitoringcontract.ControlVerification, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			verification = monitoringcontract.ControlVerification{}
			err = fmt.Errorf("Monitoring Owner control verifier panicked")
		}
	}()
	return verifier.VerifyControl(ctx, request, principal, idempotencyKey, receipt)
}

func traceDetailAuditRequest(request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) auditcontract.AppendRequest {
	attempt, step := any(nil), any(nil)
	if request.Attempt != nil {
		attempt = *request.Attempt
	}
	if request.Step != nil {
		step = *request.Step
	}
	metadata := map[string]any{
		"owner": request.Owner, "span_kind": request.SpanKind, "operation_key": request.OperationKey,
		"content_reference_present": request.ContentReference != "", "attempt": attempt, "step": step,
	}
	return auditcontract.AppendRequest{
		IdempotencyKey: traceDetailAuditIdempotencyKey(request, principal), OperationID: principal.RequestID,
		CausationID: principal.RequestID, OwnerRunID: request.OwnerExecutionID,
		Family: auditcontract.EventFamilyRuntimeOperations, Event: "monitoring.trace_detail.viewed",
		ObjectKey: "monitoring.trace_detail", RecordID: request.OwnerExecutionID,
		Actor: auditcontract.Actor{
			WorkspaceID: principal.WorkspaceID, SubjectID: principal.SubjectID, RoleKey: principal.RoleKey,
			Kind: "human", RequestID: principal.RequestID, AuthorizationRevision: principal.AuthorizationRevision,
		},
		Summary: "Viewed Owner-redacted sensitive trace detail", Metadata: metadata,
	}
}

func traceDetailAuditIdempotencyKey(request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) string {
	payload, _ := json.Marshal(struct {
		Request   monitoringcontract.TraceDetailRequest   `json:"request"`
		Principal monitoringcontract.TraceDetailPrincipal `json:"principal"`
	}{Request: request, Principal: principal})
	digest := sha256.Sum256(payload)
	return "monitoring-trace-detail:" + hex.EncodeToString(digest[:])
}

var _ modulehost.Host = monitoringModuleHost{}
var _ modulehost.TraceDetailHost = monitoringModuleHost{}
var _ modulehost.ControlHost = monitoringModuleHost{}
var _ modulehost.Provider = runtimeMonitoringProvider{}

func openMonitoringBinding(ctx context.Context, factory monitoringsdk.Factory, application monitoringsdk.ApplicationRef, host monitoringModuleHost) (monitoringsdk.Binding, error) {
	var (
		binding monitoringsdk.Binding
		err     error
	)
	if typed, ok := factory.(modulehost.Factory); ok {
		binding, err = typed.OpenModule(ctx, application, host)
	} else {
		binding, err = factory.Open(ctx, application)
	}
	if err != nil {
		return nil, err
	}
	if binding == nil {
		return nil, errors.New("Monitoring SDK Factory returned no Binding")
	}
	if err := binding.Descriptor().Validate(); err != nil {
		return nil, err
	}
	return binding, nil
}
