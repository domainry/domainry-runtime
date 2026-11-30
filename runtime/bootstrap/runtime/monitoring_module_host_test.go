package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	auditcontract "github.com/domainry/domainry-audit-sdk/contract"
	capacityplatform "github.com/domainry/domainry-foundation/capacity"
	workerplatform "github.com/domainry/domainry-foundation/worker"
	identitysdk "github.com/domainry/domainry-identity-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	monitoringmodulehost "github.com/domainry/domainry-monitoring-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	businesseventapplication "github.com/domainry/domainry-runtime/runtime/application/businessevent"
	operationsapplication "github.com/domainry/domainry-runtime/runtime/application/operations"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	operationspersistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database/operations"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/redisdiagnostics"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
)

type runtimeMonitoringStatusStub struct {
	storageErr    error
	migration     deploymentmodel.MigrationStatus
	migrationErr  error
	idempotency   deploymentmodel.IdempotencyOperationalStatus
	idempotentErr error
}

func (stub runtimeMonitoringStatusStub) StorageReadiness(context.Context) error {
	return stub.storageErr
}

func (stub runtimeMonitoringStatusStub) MonitoringMigrationStatus(context.Context) (deploymentmodel.MigrationStatus, error) {
	return stub.migration, stub.migrationErr
}

func (stub runtimeMonitoringStatusStub) IdempotencyOperationalStatusForSystem(context.Context, principalmodel.SystemScope) (deploymentmodel.IdempotencyOperationalStatus, error) {
	return stub.idempotency, stub.idempotentErr
}

type runtimeDatabaseMonitoringStub struct {
	snapshot  persistence.DatabaseMonitoringSnapshot
	available bool
}

func (stub runtimeDatabaseMonitoringStub) MonitoringDatabaseSnapshot() (persistence.DatabaseMonitoringSnapshot, bool) {
	return stub.snapshot, stub.available
}

type runtimeWorkerMonitoringStub struct {
	snapshot workerplatform.ControllerSnapshot
}

func (stub runtimeWorkerMonitoringStub) Snapshot() workerplatform.ControllerSnapshot {
	return stub.snapshot
}

type runtimeHTTPMonitoringStub struct {
	snapshot runtimehttp.RuntimeCapacitySnapshot
}

func (stub runtimeHTTPMonitoringStub) MonitoringCapacitySnapshot(context.Context) runtimehttp.RuntimeCapacitySnapshot {
	return stub.snapshot
}

type runtimeStorageCapacityStub struct {
	runtimefile.BlobStore
	snapshot runtimefile.StorageCapacitySnapshot
	err      error
}

type monitoringProviderBindingStub struct {
	provider monitoringmodulehost.Provider
}

type monitoringControlBindingStub struct {
	provider monitoringmodulehost.Provider
	executor monitoringmodulehost.ControlExecutor
}

func (stub monitoringControlBindingStub) MonitoringProvider() monitoringmodulehost.Provider {
	return stub.provider
}

func (stub monitoringControlBindingStub) MonitoringControlExecutor() monitoringmodulehost.ControlExecutor {
	return stub.executor
}

func (stub monitoringProviderBindingStub) MonitoringProvider() monitoringmodulehost.Provider {
	return stub.provider
}

func (stub runtimeStorageCapacityStub) Capacity(context.Context) (runtimefile.StorageCapacitySnapshot, error) {
	return stub.snapshot, stub.err
}

func healthyRuntimeMonitoringSources() *runtimeMonitoringSources {
	sources := newRuntimeMonitoringSources(
		runtimeMonitoringStatusStub{
			migration:   deploymentmodel.MigrationStatus{Current: true},
			idempotency: deploymentmodel.IdempotencyOperationalStatus{BacklogTotal: 4, Cleanup: deploymentmodel.IdempotencyCleanupStatus{State: "running"}},
		},
		runtimeDatabaseMonitoringStub{snapshot: persistence.DatabaseMonitoringSnapshot{Ready: true, InUse: 4, MaxOpenConnections: 10, WaitCount: 3, WaitDuration: 250 * time.Millisecond}, available: true},
		runtimeWorkerMonitoringStub{snapshot: workerplatform.ControllerSnapshot{State: workerplatform.ShutdownRunning, InFlight: 2, Limit: 8}},
		runtimeStorageCapacityStub{snapshot: runtimefile.StorageCapacitySnapshot{UsedBytes: 25, ReservedBytes: 5, AvailableBytes: 70, TotalBytes: 100}},
		nil,
		config.Config{},
	)
	sources.bindHTTP(runtimeHTTPMonitoringStub{snapshot: runtimehttp.RuntimeCapacitySnapshot{
		Admission: capacityplatform.Snapshot{GlobalInFlight: 3, GlobalLimit: 10, GlobalRate: 20, GlobalRateLimit: 100}, AdmissionAvailable: true,
		EventStream: businesseventapplication.Stats{ActiveConnections: 2, GlobalConnectionLimit: 20, BackplaneMode: "memory"}, EventStreamAvailable: true,
	}})
	return sources
}

func TestRuntimeMonitoringProviderPublishesTypedOwnerFacts(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	provider := newRuntimeMonitoringProvider(healthyRuntimeMonitoringSources())
	provider.now = func() time.Time { return at }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusHealthy || len(observation.Capacities) != 6 || len(observation.Queues) != 1 || len(observation.Dependencies) != 8 {
		t.Fatalf("observation=%+v", observation)
	}
	assertRuntimeCapacity(t, observation, runtimeHTTPInFlightCapacityKey, 3, 10, 7)
	assertRuntimeCapacity(t, observation, runtimeDatabaseCapacityKey, 4, 10, 6)
	database := runtimeCapacity(t, observation, runtimeDatabaseCapacityKey)
	if number(database.WaitCountTotal) != 3 || number(database.WaitDurationTotal) != .25 {
		t.Fatalf("database wait evidence=%+v", database)
	}
	assertRuntimeCapacity(t, observation, runtimeWorkerCapacityKey, 2, 8, 6)
	assertRuntimeCapacity(t, observation, runtimeObjectStorageCapacityKey, 25, 100, 70)
	if observation.Queues[0].State != monitoringcontract.QueueStateConverging || number(observation.Queues[0].Depth) != 4 {
		t.Fatalf("idempotency queue=%+v", observation.Queues[0])
	}
	for _, key := range []string{runtimeRedisPrincipalDependencyKey, runtimeRedisRateDependencyKey} {
		dependency := runtimeDependency(t, observation, key)
		if dependency.Required || dependency.State != monitoringcontract.DependencyNotConfigured || dependency.Meta.Availability != monitoringcontract.AvailabilityNotConfigured {
			t.Fatalf("Redis dependency=%+v", dependency)
		}
	}
}

func TestRuntimeMonitoringProviderSurfacesFailuresWithoutLeakingErrors(t *testing.T) {
	secretErr := errors.New("database password and redis token must not escape")
	sources := newRuntimeMonitoringSources(
		runtimeMonitoringStatusStub{storageErr: secretErr, migration: deploymentmodel.MigrationStatus{Current: false}, idempotentErr: secretErr},
		runtimeDatabaseMonitoringStub{snapshot: persistence.DatabaseMonitoringSnapshot{Ready: false, MaxOpenConnections: 10}, available: true},
		runtimeWorkerMonitoringStub{snapshot: workerplatform.ControllerSnapshot{State: workerplatform.ShutdownPaused, Limit: 8}},
		runtimeStorageCapacityStub{err: secretErr},
		nil,
		config.Config{RateLimitBackend: "redis", PrincipalCacheBackend: "redis"},
	)
	sources.redisSnapshot = func(context.Context, string) redisdiagnostics.ComponentSnapshot {
		return redisdiagnostics.ComponentSnapshot{Registered: true, Available: false}
	}
	provider := newRuntimeMonitoringProvider(sources)
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusUnavailable {
		t.Fatalf("status=%s observation=%+v", observation.Status, observation)
	}
	if runtimeDependency(t, observation, runtimeDatabaseDependencyKey).State != monitoringcontract.DependencyUnavailable ||
		runtimeDependency(t, observation, runtimeMigrationDependencyKey).State != monitoringcontract.DependencyDegraded ||
		runtimeDependency(t, observation, runtimeWorkerDependencyKey).State != monitoringcontract.DependencyDegraded ||
		runtimeDependency(t, observation, runtimeRedisRateDependencyKey).State != monitoringcontract.DependencyUnavailable {
		t.Fatalf("dependencies=%+v", observation.Dependencies)
	}
	if observation.Queues[0].Meta.ErrorCode != "runtime_idempotency_snapshot_unavailable" || observation.Queues[0].Depth != nil {
		t.Fatalf("idempotency queue=%+v", observation.Queues[0])
	}
}

func TestRuntimeMonitoringProviderRejectsMissingSources(t *testing.T) {
	provider := newRuntimeMonitoringProvider(nil)
	if _, err := provider.Observe(t.Context()); err == nil {
		t.Fatal("missing Runtime monitoring sources were accepted")
	}
}

func TestRuntimeMonitoringHostCollectsCompleteSnapshot(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	host := newMonitoringModuleHost(healthyRuntimeMonitoringSources(), "project", "schema", nil)
	snapshot, err := monitoringmodulehost.CollectSnapshotAt(t.Context(), "runtime-1", host, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Owners) != 1 || len(snapshot.Errors) != 0 || snapshot.Owners[0].Descriptor.Owner != runtimeMonitoringOwner || snapshot.Owners[0].Status != monitoringcontract.OwnerStatusHealthy {
		t.Fatalf("snapshot=%+v", snapshot)
	}
}

func TestRuntimeMonitoringHostRegistersModuleProviderBridge(t *testing.T) {
	moduleProvider := newRuntimeMonitoringProvider(healthyRuntimeMonitoringSources())
	providers := monitoringProvidersFrom(struct{}{}, monitoringProviderBindingStub{}, monitoringProviderBindingStub{provider: moduleProvider})
	if len(providers) != 1 || providers[0].Descriptor().Owner != runtimeMonitoringOwner {
		t.Fatalf("providers=%+v", providers)
	}
	host := newMonitoringModuleHost(healthyRuntimeMonitoringSources(), "project", "schema", nil, providers...)
	if len(host.Providers()) != 2 {
		t.Fatalf("host providers=%d", len(host.Providers()))
	}
	if _, ok := host.Providers()[0].(monitoringmodulehost.TraceDetailResolver); !ok {
		t.Fatal("Runtime Monitoring provider omitted its source-owned Trace detail resolver")
	}
}

type controlProviderStub struct {
	descriptor    monitoringcontract.OwnerDescriptor
	verifications []monitoringcontract.ControlVerification
	verifyCalls   *int
}

func (provider controlProviderStub) VerifyControl(_ context.Context, request monitoringcontract.ControlRequest, _ monitoringcontract.ControlPrincipal, _ string, receipt monitoringcontract.ControlReceipt) (monitoringcontract.ControlVerification, error) {
	if err := receipt.ValidateExecutionFor(request); err != nil {
		return monitoringcontract.ControlVerification{}, err
	}
	index := 0
	if provider.verifyCalls != nil {
		index = *provider.verifyCalls
		(*provider.verifyCalls)++
	}
	if len(provider.verifications) != 0 {
		if index >= len(provider.verifications) {
			index = len(provider.verifications) - 1
		}
		return provider.verifications[index], nil
	}
	return monitoringcontract.ControlVerification{Status: monitoringcontract.ControlVerificationVerified, ResourceState: receipt.ResourceState, QueueKey: "report.snapshot_recovery", QueueState: monitoringcontract.ControlQueueConverged, ObservedAt: time.Now().UTC()}, nil
}

func (provider controlProviderStub) Descriptor() monitoringcontract.OwnerDescriptor {
	return provider.descriptor
}

func (provider controlProviderStub) Observe(context.Context) (monitoringcontract.OwnerObservation, error) {
	return monitoringcontract.OwnerObservation{
		Descriptor: provider.descriptor, ObservedAt: time.Now().UTC(), Status: monitoringcontract.OwnerStatusDegraded,
		Capacities: []monitoringcontract.CapacityObservation{}, Queues: []monitoringcontract.QueueObservation{}, Dependencies: []monitoringcontract.DependencyObservation{}, SLOInputs: []monitoringcontract.SLOInput{},
		Controls: []monitoringcontract.ControlDescriptor{{Key: "report.retry", Label: "Retry failed Report snapshot", Effect: "write", Risk: "medium", Permission: "report.snapshots.refresh"}},
	}, nil
}

type controlExecutorStub struct {
	calls     int
	mutations int
	keys      map[string]bool
}

func (executor *controlExecutorStub) ExecuteControl(_ context.Context, request monitoringcontract.ControlRequest, _ monitoringcontract.ControlPrincipal, key string) (monitoringcontract.ControlReceipt, error) {
	executor.calls++
	replayed := executor.keys[key]
	if !replayed {
		executor.keys[key] = true
		executor.mutations++
	}
	return monitoringcontract.ControlReceipt{
		ContractVersion: monitoringcontract.ControlContractVersion, Owner: request.Owner, Control: request.Control,
		ResourceType: request.ResourceType, ResourceID: request.ResourceID, OperationID: "owner-operation-1",
		Outcome: "succeeded", ResourceState: "succeeded", Replayed: replayed, ExecutedAt: time.Now().UTC(),
	}, nil
}

type controlAuditStub struct {
	requests []auditcontract.AppendRequest
	err      error
}

func (audit *controlAuditStub) Append(_ context.Context, request auditcontract.AppendRequest) (auditcontract.Event, error) {
	if audit.err != nil {
		return auditcontract.Event{}, audit.err
	}
	event, err := auditcontract.BuildEvent(request, time.Now().UTC())
	if err != nil {
		return auditcontract.Event{}, err
	}
	audit.requests = append(audit.requests, request)
	return event, nil
}

func TestRuntimeMonitoringControlUsesOperationsIdempotencyAndAudit(t *testing.T) {
	store, err := prepareRuntimeStore(t.Context(), config.Config{DatabaseDriver: "sqlite", DBPath: filepath.Join(t.TempDir(), "runtime.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	operationsStore := operationspersistence.NewOperationsStore(store)
	operations := operationsapplication.NewOperationsApplicationService(operationsStore, nil, nil, func() string { return "monitoring-operation-1" })
	descriptor := monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{Owner: "report", Module: "report", Service: "domainry-report", Topology: "module", FreshnessSeconds: 30, ControlKeys: []string{"report.retry"}})
	verificationCalls := 0
	provider := controlProviderStub{descriptor: descriptor, verifyCalls: &verificationCalls, verifications: []monitoringcontract.ControlVerification{
		{Status: monitoringcontract.ControlVerificationPending, ResourceState: "refreshing", QueueKey: "report.snapshot_recovery", QueueState: monitoringcontract.ControlQueuePending, ObservedAt: time.Now().UTC()},
		{Status: monitoringcontract.ControlVerificationVerified, ResourceState: "succeeded", QueueKey: "report.snapshot_recovery", QueueState: monitoringcontract.ControlQueueConverged, ObservedAt: time.Now().UTC()},
	}}
	executor := &controlExecutorStub{keys: map[string]bool{}}
	audit := &controlAuditStub{}
	host := newMonitoringModuleHost(healthyRuntimeMonitoringSources(), "project", "schema", audit, provider).withControlExecution(operations, map[string]monitoringmodulehost.ControlExecutor{"report": executor}, map[string]monitoringmodulehost.ControlVerifier{"report": provider})

	now := time.Now().UTC()
	bundle := identitysdk.AccessBundle{
		ContractVersion: identitysdk.CurrentPolicyBundleVersion, AuthorizationRevision: "revision-1", ExpiresAt: now.Add(time.Hour),
		Subject:        identitysdk.Subject{WorkspaceID: "workspace", SubjectID: "operator"},
		FunctionGrants: []identitysdk.FunctionGrant{{Resource: "report.snapshots", Action: "refresh", Effect: identitysdk.EffectAllow}},
		DataPolicies:   []identitysdk.DataPolicy{{Key: "report-snapshots-refresh", Resource: "report.snapshots", Action: "refresh", Effect: identitysdk.EffectAllow, DataScopes: []identitysdk.DataScope{identitysdk.DataScopeAll}}},
	}
	identityPrincipal := identitysdk.Principal{Known: true, WorkspaceID: "workspace", UserID: "operator", RoleKey: "operator", AuthorizationRevision: "revision-1", AccessBundle: &bundle}
	ctx := identitysdk.WithRequestIdentity(t.Context(), identitysdk.RequestIdentity{AccessToken: "browser-token", Principal: identityPrincipal})
	request := monitoringcontract.ControlRequest{ContractVersion: monitoringcontract.ControlContractVersion, Owner: "report", Control: "report.retry", ResourceType: "report", ResourceID: "sales", Reason: "Recover failed snapshot", Reference: "INC-42"}
	principal := monitoringcontract.ControlPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RoleKey: "operator", AuthorizationRevision: "revision-1", RequestID: "request-1"}
	first, err := host.ExecuteControl(ctx, request, principal, "control-1")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := host.ExecuteControl(ctx, request, principal, "control-1")
	if err != nil {
		t.Fatal(err)
	}
	if first.OperationID == "" || first.Replayed || first.Verification == nil || first.Verification.Status != monitoringcontract.ControlVerificationPending || replay.OperationID != first.OperationID || !replay.Replayed || replay.Verification == nil || replay.Verification.Status != monitoringcontract.ControlVerificationVerified || executor.mutations != 1 || executor.calls != 2 || verificationCalls != 2 {
		t.Fatalf("first=%+v replay=%+v executor=%+v", first, replay, executor)
	}
	if len(audit.requests) != 6 || audit.requests[0].Event != "monitoring.control.requested" || audit.requests[1].Event != "monitoring.control.executed" || audit.requests[1].OperationID != first.OperationID || audit.requests[2].Event != "monitoring.control.verification_observed" || audit.requests[5].Event != "monitoring.control.verification_observed" {
		t.Fatalf("audit requests=%+v", audit.requests)
	}
	if audit.requests[0].Metadata["replayed_operation"] != false || audit.requests[1].Metadata["replayed_operation"] != false || audit.requests[4].Metadata["replayed_operation"] != true || audit.requests[2].Metadata["verification_status"] != monitoringcontract.ControlVerificationPending || audit.requests[5].Metadata["verification_status"] != monitoringcontract.ControlVerificationVerified {
		t.Fatalf("audit replay evidence=%+v", audit.requests)
	}
	if audit.requests[0].Summary != "Requested source-owned Monitoring recovery control" || audit.requests[1].Summary != "Executed source-owned Monitoring recovery control" {
		t.Fatalf("audit summaries=%+v", audit.requests)
	}

	audit.err = errors.New("audit unavailable")
	if _, err := host.ExecuteControl(ctx, request, principal, "control-2"); monitoringcontract.ControlErrorCodeOf(err) != monitoringcontract.ControlErrorAuditUnavailable || executor.mutations != 1 {
		t.Fatalf("audit failure err=%v mutations=%d", err, executor.mutations)
	}
}

func TestRuntimeMonitoringControlRegistryRequiresSourceProvider(t *testing.T) {
	provider := controlProviderStub{descriptor: monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{Owner: "report", Module: "report", Service: "domainry-report", Topology: "module", FreshnessSeconds: 30})}
	executor := &controlExecutorStub{keys: map[string]bool{}}
	executors, verifiers, err := monitoringControlExecutorsFrom(struct{}{}, monitoringControlBindingStub{provider: provider, executor: executor})
	if err != nil || executors["report"] != executor || verifiers["report"] == nil {
		t.Fatalf("executors=%v verifiers=%v err=%v", executors, verifiers, err)
	}
	if _, _, err := monitoringControlExecutorsFrom(struct {
		monitoringControlExecutorBinding
	}{monitoringControlExecutorBinding: monitoringControlBindingStub{executor: executor}}); err == nil {
		t.Fatal("control executor without provider accepted")
	}
	if _, _, err := monitoringControlExecutorsFrom(monitoringControlBindingStub{provider: newRuntimeMonitoringProvider(healthyRuntimeMonitoringSources()), executor: executor}); err == nil {
		t.Fatal("control executor without source-owned verifier accepted")
	}
}

func TestControlVerificationAuditIsStableAcrossEquivalentPollRequests(t *testing.T) {
	request := monitoringcontract.ControlRequest{ContractVersion: monitoringcontract.ControlContractVersion, Owner: "report", Control: "report.retry", ResourceType: "report", ResourceID: "sales", Reason: "Recover failed snapshot"}
	principal := monitoringcontract.ControlPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RoleKey: "operator", AuthorizationRevision: "revision-1", RequestID: "request-1"}
	revision := int64(2)
	receipt := monitoringcontract.ControlReceipt{
		ContractVersion: monitoringcontract.ControlContractVersion, Owner: request.Owner, Control: request.Control,
		ResourceType: request.ResourceType, ResourceID: request.ResourceID, OperationID: "operation-1", Outcome: "succeeded", ResourceState: "succeeded", ExecutedAt: time.Now().UTC(),
		Verification: &monitoringcontract.ControlVerification{Status: monitoringcontract.ControlVerificationVerified, ResourceState: "succeeded", Revision: &revision, QueueKey: "report.snapshot_recovery", QueueState: monitoringcontract.ControlQueueConverged, ObservedAt: time.Now().UTC()},
	}
	first := controlVerificationAuditRequest(request, principal, "control-1", receipt)
	principal.RequestID = "request-2"
	second := controlVerificationAuditRequest(request, principal, "control-1", receipt)
	if first.IdempotencyKey != second.IdempotencyKey || first.CausationID != receipt.OperationID || second.CausationID != receipt.OperationID || first.Actor.RequestID != receipt.OperationID || second.Actor.RequestID != receipt.OperationID {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
}

type traceDetailProviderStub struct {
	descriptor monitoringcontract.OwnerDescriptor
	detail     monitoringcontract.TraceDetail
	err        error
	principal  monitoringcontract.TraceDetailPrincipal
}

type runtimeTraceDetailSourceStub struct {
	detail monitoringcontract.TraceDetail
	err    error
}

func (source runtimeTraceDetailSourceStub) RuntimeTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	return source.detail, source.err
}

func TestRuntimeMonitoringProviderRoutesValidatedRuntimeTraceDetail(t *testing.T) {
	executionID := "rtpub_" + strings.Repeat("a", 32)
	attempt := 1
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: runtimeMonitoringOwner,
		OwnerExecutionID: executionID, ContentReference: "runtime_publication:" + strings.Repeat("b", 64),
		SpanKind: "runtime", OperationKey: "runtime.publication.execute", Attempt: &attempt,
	}
	payload := json.RawMessage(`{"status":"accepted"}`)
	digest := sha256.Sum256(payload)
	detail := monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: request.Owner,
		OwnerExecutionID: request.OwnerExecutionID, ContentReference: request.ContentReference, SpanKind: request.SpanKind,
		Title: "Runtime publication handoff", Redacted: true, RetrievedAt: time.Now().UTC(),
		Sections: []monitoringcontract.TraceDetailSection{{
			Key: "state", Label: "State", MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload,
			PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: int64(len(payload)),
		}},
	}
	sources := healthyRuntimeMonitoringSources()
	sources.traceDetail = runtimeTraceDetailSourceStub{detail: detail}
	provider := newRuntimeMonitoringProvider(sources)
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RequestID: strings.Repeat("3", 32)}
	resolved, err := provider.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || resolved.ValidateFor(request) != nil {
		t.Fatalf("detail=%+v err=%v", resolved, err)
	}
}

func (provider *traceDetailProviderStub) Descriptor() monitoringcontract.OwnerDescriptor {
	return provider.descriptor
}
func (*traceDetailProviderStub) Observe(context.Context) (monitoringcontract.OwnerObservation, error) {
	return monitoringcontract.OwnerObservation{}, errors.New("not used")
}
func (provider *traceDetailProviderStub) ResolveTraceDetail(_ context.Context, _ monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	provider.principal = principal
	return provider.detail, provider.err
}

type traceDetailAuditStub struct {
	request auditcontract.AppendRequest
	err     error
}

func (audit *traceDetailAuditStub) Append(_ context.Context, request auditcontract.AppendRequest) (auditcontract.Event, error) {
	audit.request = request
	return auditcontract.Event{}, audit.err
}

func TestRuntimeMonitoringTraceDetailRequiresSuccessfulAuditBeforeDisclosure(t *testing.T) {
	content := json.RawMessage(`{"prompt":"[redacted]"}`)
	digest := sha256.Sum256(content)
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: "agent", OwnerExecutionID: "run-1",
		ContentReference: "model_attempt:0:1", SpanKind: "model", OperationKey: "agent.conversation.model",
	}
	provider := &traceDetailProviderStub{
		descriptor: monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{Owner: "agent", Module: "agent", Service: "domainry-agent", Topology: "module", FreshnessSeconds: 60}),
		detail: monitoringcontract.TraceDetail{
			ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: request.Owner, OwnerExecutionID: request.OwnerExecutionID,
			ContentReference: request.ContentReference, SpanKind: request.SpanKind, Title: "Model attempt", Redacted: true, RetrievedAt: time.Now().UTC(),
			Sections: []monitoringcontract.TraceDetailSection{{Key: "input", Label: "Input", MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: content, PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: int64(len(content))}},
		},
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-1", SubjectID: "user-1", RoleKey: "operator", AuthorizationRevision: "revision-1", RequestID: "0123456789abcdef0123456789abcdef"}
	audit := &traceDetailAuditStub{}
	host := newMonitoringModuleHost(healthyRuntimeMonitoringSources(), "project", "schema", audit, provider)
	detail, err := host.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || len(detail.Sections) != 1 {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	if provider.principal != principal {
		t.Fatalf("Owner principal=%+v want=%+v", provider.principal, principal)
	}
	if audit.request.Family != auditcontract.EventFamilyRuntimeOperations || audit.request.Event != "monitoring.trace_detail.viewed" || audit.request.Actor.WorkspaceID != principal.WorkspaceID || audit.request.Actor.SubjectID != principal.SubjectID || audit.request.OwnerRunID != request.OwnerExecutionID || !strings.HasPrefix(audit.request.IdempotencyKey, "monitoring-trace-detail:") {
		t.Fatalf("audit request=%+v", audit.request)
	}
	encoded, _ := json.Marshal(audit.request)
	if strings.Contains(string(encoded), `"prompt"`) || strings.Contains(string(encoded), `"[redacted]"`) {
		t.Fatalf("sensitive content escaped into Audit: %s", encoded)
	}

	audit.err = errors.New("audit storage unavailable")
	if leaked, err := host.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorAuditUnavailable || len(leaked.Sections) != 0 {
		t.Fatalf("audit failure leaked detail=%+v err=%v", leaked, err)
	}
}

func TestRuntimeMonitoringTraceDetailFailsClosedForMissingOrBrokenOwner(t *testing.T) {
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace-1", SubjectID: "user-1", RequestID: "0123456789abcdef0123456789abcdef"}
	request := monitoringcontract.TraceDetailRequest{ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: "runtime", OwnerExecutionID: "run-1", SpanKind: "http", OperationKey: "runtime.http"}
	host := newMonitoringModuleHost(healthyRuntimeMonitoringSources(), "project", "schema", &traceDetailAuditStub{})
	if _, err := host.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorUnavailable {
		t.Fatalf("owner without resolver err=%v", err)
	}
	request.Owner = "missing"
	if _, err := host.ResolveTraceDetail(t.Context(), request, principal); monitoringcontract.TraceDetailErrorCodeOf(err) != monitoringcontract.TraceDetailErrorNotFound {
		t.Fatalf("missing owner err=%v", err)
	}
}

func TestRuntimeMonitoringTraceDetailDelegatesStandaloneOwnerAndAuditsBeforeDisclosure(t *testing.T) {
	payload := json.RawMessage(`{"status":"completed"}`)
	digest := sha256.Sum256(payload)
	attempt := 1
	request := monitoringcontract.TraceDetailRequest{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: "evaluation",
		OwnerExecutionID: "evaluationattempt_" + strings.Repeat("a", 64), ContentReference: "evaluation_attempt:" + strings.Repeat("b", 64),
		SpanKind: "evaluation", OperationKey: "evaluation.attempt", Attempt: &attempt,
	}
	resolver := &traceDetailProviderStub{detail: monitoringcontract.TraceDetail{
		ContractVersion: monitoringcontract.TraceDetailContractVersion, Owner: request.Owner, OwnerExecutionID: request.OwnerExecutionID,
		ContentReference: request.ContentReference, SpanKind: request.SpanKind, Title: "Evaluation attempt", Redacted: true, RetrievedAt: time.Now().UTC(),
		Sections: []monitoringcontract.TraceDetailSection{{Key: "outcome", Label: "Outcome", MediaType: monitoringcontract.TraceDetailMediaTypeJSON, Content: payload, PayloadSHA256: hex.EncodeToString(digest[:]), OriginalBytes: int64(len(payload))}},
	}}
	audit := &traceDetailAuditStub{}
	host, err := newMonitoringModuleHostWithResolvers(healthyRuntimeMonitoringSources(), "project", "schema", audit, map[string]monitoringmodulehost.TraceDetailResolver{"evaluation": resolver})
	if err != nil {
		t.Fatal(err)
	}
	principal := monitoringcontract.TraceDetailPrincipal{WorkspaceID: "workspace", SubjectID: "operator", RequestID: strings.Repeat("1", 32)}
	detail, err := host.ResolveTraceDetail(t.Context(), request, principal)
	if err != nil || detail.ValidateFor(request) != nil || resolver.principal != principal {
		t.Fatalf("detail=%+v principal=%+v err=%v", detail, resolver.principal, err)
	}
	if audit.request.Event != "monitoring.trace_detail.viewed" || audit.request.OwnerRunID != request.OwnerExecutionID {
		t.Fatalf("audit=%+v", audit.request)
	}
	if len(host.Providers()) != 1 {
		t.Fatalf("standalone detail resolver leaked into snapshot registry: %d providers", len(host.Providers()))
	}
}

func TestRuntimeMonitoringTraceDetailRejectsExternalResolverThatShadowsLocalOwner(t *testing.T) {
	resolver := &traceDetailProviderStub{}
	if _, err := newMonitoringModuleHostWithResolvers(healthyRuntimeMonitoringSources(), "project", "schema", nil, map[string]monitoringmodulehost.TraceDetailResolver{"runtime": resolver}); err == nil {
		t.Fatal("external resolver shadowed local Runtime Owner")
	}
}

func assertRuntimeCapacity(t *testing.T, observation monitoringcontract.OwnerObservation, key string, current, limit, headroom float64) {
	t.Helper()
	for _, capacity := range observation.Capacities {
		if capacity.Key != key {
			continue
		}
		if number(capacity.Current) != current || number(capacity.ConfiguredLimit) != limit || number(capacity.Headroom) != headroom || capacity.Meta.Availability != monitoringcontract.AvailabilityAvailable {
			t.Fatalf("capacity %s=%+v", key, capacity)
		}
		return
	}
	t.Fatalf("capacity %s is missing", key)
}

func runtimeCapacity(t *testing.T, observation monitoringcontract.OwnerObservation, key string) monitoringcontract.CapacityObservation {
	t.Helper()
	for _, capacity := range observation.Capacities {
		if capacity.Key == key {
			return capacity
		}
	}
	t.Fatalf("capacity %s is missing", key)
	return monitoringcontract.CapacityObservation{}
}

func runtimeDependency(t *testing.T, observation monitoringcontract.OwnerObservation, key string) monitoringcontract.DependencyObservation {
	t.Helper()
	for _, dependency := range observation.Dependencies {
		if dependency.Key == key {
			return dependency
		}
	}
	t.Fatalf("dependency %s is missing", key)
	return monitoringcontract.DependencyObservation{}
}

func number(value *float64) float64 {
	if value == nil {
		return -1
	}
	return *value
}
