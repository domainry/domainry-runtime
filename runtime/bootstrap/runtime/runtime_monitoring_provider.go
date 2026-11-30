package runtime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	workerplatform "github.com/domainry/domainry-foundation/worker"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-monitoring-sdk/modulehost"
	"github.com/domainry/domainry-runtime/pkg/runtimefile"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
	principalmodel "github.com/domainry/domainry-runtime/runtime/domain/principal/model"
	persistence "github.com/domainry/domainry-runtime/runtime/infrastructure/persistence/database"
	"github.com/domainry/domainry-runtime/runtime/infrastructure/redisdiagnostics"
	"github.com/domainry/domainry-runtime/runtime/platform/config"
	runtimehttp "github.com/domainry/domainry-runtime/runtime/transport/http"
)

const (
	runtimeDatabaseCapacityKey         = "runtime.db_pool"
	runtimeHTTPInFlightCapacityKey     = "runtime.http_in_flight"
	runtimeHTTPRateCapacityKey         = "runtime.http_rate"
	runtimeObjectStorageCapacityKey    = "runtime.object_storage"
	runtimeSSECapacityKey              = "runtime.sse_connections"
	runtimeWorkerCapacityKey           = "runtime.worker_concurrency"
	runtimeIdempotencyQueueKey         = "runtime.idempotency_cleanup"
	runtimeDatabaseDependencyKey       = "runtime.database"
	runtimeEventStreamDependencyKey    = "runtime.event_stream"
	runtimeIdempotencyDependencyKey    = "runtime.idempotency"
	runtimeMigrationDependencyKey      = "runtime.migration"
	runtimeObjectStorageDependencyKey  = "runtime.object_storage"
	runtimeRedisPrincipalDependencyKey = "runtime.redis_principal_cache"
	runtimeRedisRateDependencyKey      = "runtime.redis_rate_limit"
	runtimeWorkerDependencyKey         = "runtime.worker"
)

type runtimeMonitoringStatus interface {
	StorageReadiness(context.Context) error
	MonitoringMigrationStatus(context.Context) (deploymentmodel.MigrationStatus, error)
	IdempotencyOperationalStatusForSystem(context.Context, principalmodel.SystemScope) (deploymentmodel.IdempotencyOperationalStatus, error)
}

type runtimeDatabaseMonitoringSource interface {
	MonitoringDatabaseSnapshot() (persistence.DatabaseMonitoringSnapshot, bool)
}

type runtimeWorkerMonitoringSource interface {
	Snapshot() workerplatform.ControllerSnapshot
}

type runtimeHTTPMonitoringSource interface {
	MonitoringCapacitySnapshot(context.Context) runtimehttp.RuntimeCapacitySnapshot
}

type runtimeRedisSnapshotSource func(context.Context, string) redisdiagnostics.ComponentSnapshot

type runtimeTraceDetailSource interface {
	RuntimeTraceDetail(context.Context, monitoringcontract.TraceDetailRequest, monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error)
}

// runtimeMonitoringSources is the process composition-owned join point for
// Runtime facts. Every fact still comes from the component that enforces it;
// Monitor never parses Prometheus output or reads private database tables.
type runtimeMonitoringSources struct {
	status                   runtimeMonitoringStatus
	database                 runtimeDatabaseMonitoringSource
	worker                   runtimeWorkerMonitoringSource
	objectStorage            runtimefile.BlobStore
	rateLimitRedisConfigured bool
	principalRedisConfigured bool
	redisSnapshot            runtimeRedisSnapshotSource
	traceDetail              runtimeTraceDetailSource

	mu   sync.RWMutex
	http runtimeHTTPMonitoringSource
}

func newRuntimeMonitoringSources(status runtimeMonitoringStatus, database runtimeDatabaseMonitoringSource, worker runtimeWorkerMonitoringSource, objectStorage runtimefile.BlobStore, traceDetail runtimeTraceDetailSource, cfg config.Config) *runtimeMonitoringSources {
	return &runtimeMonitoringSources{
		status: status, database: database, worker: worker, objectStorage: objectStorage, traceDetail: traceDetail,
		rateLimitRedisConfigured: strings.EqualFold(strings.TrimSpace(cfg.RateLimitBackend), "redis"),
		principalRedisConfigured: strings.EqualFold(strings.TrimSpace(cfg.PrincipalCacheBackend), "redis"),
		redisSnapshot:            redisdiagnostics.Snapshot,
	}
}

func (sources *runtimeMonitoringSources) bindHTTP(source runtimeHTTPMonitoringSource) {
	if sources == nil {
		return
	}
	sources.mu.Lock()
	sources.http = source
	sources.mu.Unlock()
}

func (sources *runtimeMonitoringSources) httpSnapshot(ctx context.Context) (runtimehttp.RuntimeCapacitySnapshot, bool) {
	if sources == nil {
		return runtimehttp.RuntimeCapacitySnapshot{}, false
	}
	sources.mu.RLock()
	source := sources.http
	sources.mu.RUnlock()
	if source == nil {
		return runtimehttp.RuntimeCapacitySnapshot{}, false
	}
	return source.MonitoringCapacitySnapshot(ctx), true
}

type runtimeMonitoringProvider struct {
	sources    *runtimeMonitoringSources
	descriptor monitoringcontract.OwnerDescriptor
	now        func() time.Time
}

func newRuntimeMonitoringProvider(sources *runtimeMonitoringSources) runtimeMonitoringProvider {
	return runtimeMonitoringProvider{
		sources: sources,
		descriptor: monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{
			Owner: runtimeMonitoringOwner, Module: "runtime", Service: "domainry-runtime", Topology: "module", FreshnessSeconds: 60,
			CapacityKeys: []string{
				runtimeDatabaseCapacityKey, runtimeHTTPInFlightCapacityKey, runtimeHTTPRateCapacityKey,
				runtimeObjectStorageCapacityKey, runtimeSSECapacityKey, runtimeWorkerCapacityKey,
			},
			QueueKeys: []string{runtimeIdempotencyQueueKey},
			DependencyKeys: []string{
				runtimeDatabaseDependencyKey, runtimeEventStreamDependencyKey, runtimeIdempotencyDependencyKey,
				runtimeMigrationDependencyKey, runtimeObjectStorageDependencyKey,
				runtimeRedisPrincipalDependencyKey, runtimeRedisRateDependencyKey, runtimeWorkerDependencyKey,
			},
			SLOKeys: []string{}, ControlKeys: []string{},
		}),
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (provider runtimeMonitoringProvider) Descriptor() monitoringcontract.OwnerDescriptor {
	return provider.descriptor
}

func (provider runtimeMonitoringProvider) ResolveTraceDetail(ctx context.Context, request monitoringcontract.TraceDetailRequest, principal monitoringcontract.TraceDetailPrincipal) (monitoringcontract.TraceDetail, error) {
	if err := request.Validate(); err != nil || request.Owner != runtimeMonitoringOwner {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorInvalid, err)
	}
	if err := principal.Validate(); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorDenied, err)
	}
	if provider.sources == nil || provider.sources.traceDetail == nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, nil)
	}
	detail, err := provider.sources.traceDetail.RuntimeTraceDetail(ctx, request, principal)
	if err != nil {
		return monitoringcontract.TraceDetail{}, err
	}
	if err := detail.ValidateFor(request); err != nil {
		return monitoringcontract.TraceDetail{}, monitoringcontract.NewTraceDetailError(monitoringcontract.TraceDetailErrorUnavailable, err)
	}
	return detail, nil
}

func (provider runtimeMonitoringProvider) Observe(ctx context.Context) (monitoringcontract.OwnerObservation, error) {
	if provider.sources == nil || provider.sources.status == nil {
		return monitoringcontract.OwnerObservation{}, errors.New("runtime monitoring sources are required")
	}
	observedAt := provider.now().UTC()
	capacities := provider.capacityObservations(ctx, observedAt)
	idempotencyQueue, idempotencyDependency := provider.idempotencyObservation(ctx, observedAt)
	dependencies := []monitoringcontract.DependencyObservation{
		provider.databaseDependency(ctx, observedAt),
		provider.eventStreamDependency(ctx, observedAt),
		idempotencyDependency,
		provider.migrationDependency(ctx, observedAt),
		provider.objectStorageDependency(ctx, observedAt),
		provider.redisDependency(ctx, observedAt, runtimeRedisPrincipalDependencyKey, redisdiagnostics.ComponentPrincipalCache, provider.sources.principalRedisConfigured),
		provider.redisDependency(ctx, observedAt, runtimeRedisRateDependencyKey, redisdiagnostics.ComponentRateLimit, provider.sources.rateLimitRedisConfigured),
		provider.workerDependency(observedAt),
	}
	observation := monitoringcontract.OwnerObservation{
		Descriptor: provider.descriptor, ObservedAt: observedAt,
		Status:     runtimeObservationStatus(capacities, []monitoringcontract.QueueObservation{idempotencyQueue}, dependencies),
		Capacities: capacities, Queues: []monitoringcontract.QueueObservation{idempotencyQueue}, Dependencies: dependencies,
		SLOInputs: []monitoringcontract.SLOInput{}, Controls: []monitoringcontract.ControlDescriptor{},
	}
	return observation.Normalize(), nil
}

func (provider runtimeMonitoringProvider) capacityObservations(ctx context.Context, observedAt time.Time) []monitoringcontract.CapacityObservation {
	httpInFlight, httpRate, eventStream := provider.httpCapacities(ctx, observedAt)
	return []monitoringcontract.CapacityObservation{
		provider.databaseCapacity(observedAt), httpInFlight, httpRate,
		provider.objectStorageCapacity(ctx, observedAt), eventStream, provider.workerCapacity(observedAt),
	}
}

func (provider runtimeMonitoringProvider) httpCapacities(ctx context.Context, observedAt time.Time) (monitoringcontract.CapacityObservation, monitoringcontract.CapacityObservation, monitoringcontract.CapacityObservation) {
	snapshot, bound := provider.sources.httpSnapshot(ctx)
	if !bound || !snapshot.AdmissionAvailable {
		return unknownCapacity(runtimeHTTPInFlightCapacityKey, "concurrency", "requests", "runtime.admission", "runtime_http_not_bound"),
			unknownCapacity(runtimeHTTPRateCapacityKey, "rate", "requests_per_minute", "runtime.rate", "runtime_http_not_bound"),
			unknownCapacity(runtimeSSECapacityKey, "connections", "connections", "runtime.sse", "runtime_http_not_bound")
	}
	inFlight := boundedCapacity(runtimeHTTPInFlightCapacityKey, "concurrency", "runtime_admission", "requests", "runtime.admission", observedAt, float64(snapshot.Admission.GlobalInFlight), float64(snapshot.Admission.GlobalLimit), 0, .70, .85)
	rate := boundedCapacity(runtimeHTTPRateCapacityKey, "rate", "runtime_admission", "requests_per_minute", "runtime.rate", observedAt, float64(snapshot.Admission.GlobalRate), float64(snapshot.Admission.GlobalRateLimit), 0, .70, .85)
	if !snapshot.EventStreamAvailable || snapshot.EventStream.GlobalConnectionLimit < 1 {
		return inFlight, rate, unknownCapacity(runtimeSSECapacityKey, "connections", "connections", "runtime.sse", "runtime_sse_snapshot_unavailable")
	}
	eventStream := boundedCapacity(runtimeSSECapacityKey, "connections", "runtime_event_stream", "connections", "runtime.sse", observedAt, float64(snapshot.EventStream.ActiveConnections), float64(snapshot.EventStream.GlobalConnectionLimit), 0, .70, .85)
	return inFlight, rate, eventStream
}

func (provider runtimeMonitoringProvider) databaseCapacity(observedAt time.Time) monitoringcontract.CapacityObservation {
	if provider.sources.database == nil {
		return unknownCapacity(runtimeDatabaseCapacityKey, "connections", "connections", "runtime.db_pool", "runtime_database_snapshot_unavailable")
	}
	snapshot, available := provider.sources.database.MonitoringDatabaseSnapshot()
	if !available || snapshot.MaxOpenConnections < 1 {
		return unknownCapacity(runtimeDatabaseCapacityKey, "connections", "connections", "runtime.db_pool", "runtime_database_limit_unknown")
	}
	observation := boundedCapacity(runtimeDatabaseCapacityKey, "connections", "runtime_database", "connections", "runtime.db_pool", observedAt, float64(snapshot.InUse), float64(snapshot.MaxOpenConnections), 0, .70, .85)
	observation.WaitCountTotal = monitoringcontract.Number(float64(snapshot.WaitCount))
	observation.WaitDurationTotal = monitoringcontract.Number(snapshot.WaitDuration.Seconds())
	if snapshot.PoolDegraded && observation.State != monitoringcontract.CapacityStateExhausted {
		observation.State = monitoringcontract.CapacityStateCritical
	}
	return observation
}

func (provider runtimeMonitoringProvider) workerCapacity(observedAt time.Time) monitoringcontract.CapacityObservation {
	if provider.sources.worker == nil {
		return unknownCapacity(runtimeWorkerCapacityKey, "concurrency", "workers", "runtime.worker", "runtime_worker_snapshot_unavailable")
	}
	snapshot := provider.sources.worker.Snapshot()
	if snapshot.Limit < 1 {
		return unknownCapacity(runtimeWorkerCapacityKey, "concurrency", "workers", "runtime.worker", "runtime_worker_limit_unknown")
	}
	return boundedCapacity(runtimeWorkerCapacityKey, "concurrency", "runtime_worker", "workers", "runtime.worker", observedAt, float64(snapshot.InFlight), float64(snapshot.Limit), 0, .70, .85)
}

func (provider runtimeMonitoringProvider) objectStorageCapacity(ctx context.Context, observedAt time.Time) monitoringcontract.CapacityObservation {
	if provider.sources.objectStorage == nil {
		return notConfiguredCapacity(runtimeObjectStorageCapacityKey, "storage", "bytes", "runtime.storage")
	}
	source, ok := provider.sources.objectStorage.(runtimefile.StorageCapacitySource)
	if !ok {
		return unknownCapacity(runtimeObjectStorageCapacityKey, "storage", "bytes", "runtime.storage", "runtime_storage_capacity_unsupported")
	}
	snapshot, err := source.Capacity(ctx)
	if err != nil || !validStorageCapacity(snapshot) {
		return unknownCapacity(runtimeObjectStorageCapacityKey, "storage", "bytes", "runtime.storage", "runtime_storage_capacity_unavailable")
	}
	return boundedCapacity(runtimeObjectStorageCapacityKey, "storage", "runtime_storage", "bytes", "runtime.storage", observedAt, float64(snapshot.UsedBytes), float64(snapshot.TotalBytes), float64(snapshot.ReservedBytes), .75, .90)
}

func validStorageCapacity(snapshot runtimefile.StorageCapacitySnapshot) bool {
	return snapshot.TotalBytes > 0 && snapshot.UsedBytes <= snapshot.TotalBytes &&
		snapshot.ReservedBytes <= snapshot.TotalBytes-snapshot.UsedBytes &&
		snapshot.AvailableBytes == snapshot.TotalBytes-snapshot.UsedBytes-snapshot.ReservedBytes
}

func (provider runtimeMonitoringProvider) databaseDependency(ctx context.Context, observedAt time.Time) monitoringcontract.DependencyObservation {
	state := monitoringcontract.DependencyAvailable
	if err := provider.sources.status.StorageReadiness(ctx); err != nil {
		state = monitoringcontract.DependencyUnavailable
	} else if provider.sources.database == nil {
		return unknownDependency(runtimeDatabaseDependencyKey, "database", true, "runtime_database", "runtime_database_snapshot_unavailable")
	} else if snapshot, available := provider.sources.database.MonitoringDatabaseSnapshot(); !available {
		return unknownDependency(runtimeDatabaseDependencyKey, "database", true, "runtime_database", "runtime_database_snapshot_unavailable")
	} else if !snapshot.Ready || snapshot.PoolDegraded {
		state = monitoringcontract.DependencyDegraded
	}
	return knownDependency(runtimeDatabaseDependencyKey, "database", true, observedAt, "runtime_database", state, nil)
}

func (provider runtimeMonitoringProvider) migrationDependency(ctx context.Context, observedAt time.Time) monitoringcontract.DependencyObservation {
	state := monitoringcontract.DependencyAvailable
	migration, err := provider.sources.status.MonitoringMigrationStatus(ctx)
	if err != nil {
		state = monitoringcontract.DependencyUnavailable
	} else if !migration.Current {
		state = monitoringcontract.DependencyDegraded
	}
	return knownDependency(runtimeMigrationDependencyKey, "schema", true, observedAt, "runtime_migration", state, nil)
}

func (provider runtimeMonitoringProvider) workerDependency(observedAt time.Time) monitoringcontract.DependencyObservation {
	if provider.sources.worker == nil {
		return unknownDependency(runtimeWorkerDependencyKey, "worker", true, "runtime_worker", "runtime_worker_snapshot_unavailable")
	}
	snapshot := provider.sources.worker.Snapshot()
	state := monitoringcontract.DependencyUnknown
	switch snapshot.State {
	case workerplatform.ShutdownRunning:
		state = monitoringcontract.DependencyAvailable
	case workerplatform.ShutdownPaused, workerplatform.ShutdownDraining:
		state = monitoringcontract.DependencyDegraded
	case workerplatform.ShutdownStopped:
		state = monitoringcontract.DependencyUnavailable
	default:
		return unknownDependency(runtimeWorkerDependencyKey, "worker", true, "runtime_worker", "runtime_worker_state_unknown")
	}
	return knownDependency(runtimeWorkerDependencyKey, "worker", true, observedAt, "runtime_worker", state, nil)
}

func (provider runtimeMonitoringProvider) eventStreamDependency(ctx context.Context, observedAt time.Time) monitoringcontract.DependencyObservation {
	snapshot, bound := provider.sources.httpSnapshot(ctx)
	if !bound || !snapshot.EventStreamAvailable {
		return unknownDependency(runtimeEventStreamDependencyKey, "stream", true, "runtime_event_stream", "runtime_sse_snapshot_unavailable")
	}
	state := monitoringcontract.DependencyAvailable
	if strings.EqualFold(strings.TrimSpace(snapshot.EventStream.BackplaneMode), "unavailable") {
		state = monitoringcontract.DependencyUnavailable
	}
	return knownDependency(runtimeEventStreamDependencyKey, "stream", true, observedAt, "runtime_event_stream", state, nil)
}

func (provider runtimeMonitoringProvider) objectStorageDependency(ctx context.Context, observedAt time.Time) monitoringcontract.DependencyObservation {
	if provider.sources.objectStorage == nil {
		return monitoringcontract.DependencyObservation{
			Key: runtimeObjectStorageDependencyKey, Owner: runtimeMonitoringOwner, Kind: "storage", Required: true,
			Meta: monitoringcontract.NotConfiguredMeta("runtime_storage", "status"), State: monitoringcontract.DependencyNotConfigured,
		}
	}
	source, ok := provider.sources.objectStorage.(runtimefile.StorageCapacitySource)
	if !ok {
		return unknownDependency(runtimeObjectStorageDependencyKey, "storage", true, "runtime_storage", "runtime_storage_health_unsupported")
	}
	snapshot, err := source.Capacity(ctx)
	state := monitoringcontract.DependencyAvailable
	if err != nil {
		state = monitoringcontract.DependencyUnavailable
	} else if !validStorageCapacity(snapshot) {
		state = monitoringcontract.DependencyDegraded
	}
	return knownDependency(runtimeObjectStorageDependencyKey, "storage", true, observedAt, "runtime_storage", state, nil)
}

func (provider runtimeMonitoringProvider) redisDependency(ctx context.Context, observedAt time.Time, key, component string, configured bool) monitoringcontract.DependencyObservation {
	if !configured {
		return monitoringcontract.DependencyObservation{
			Key: key, Owner: runtimeMonitoringOwner, Kind: "cache", Required: false,
			Meta: monitoringcontract.NotConfiguredMeta("runtime_redis", "status"), State: monitoringcontract.DependencyNotConfigured,
		}
	}
	if provider.sources.redisSnapshot == nil {
		return unknownDependency(key, "cache", true, "runtime_redis", "runtime_redis_snapshot_unavailable")
	}
	snapshot := provider.sources.redisSnapshot(ctx, component)
	state := monitoringcontract.DependencyAvailable
	if !snapshot.Registered || !snapshot.Available {
		state = monitoringcontract.DependencyUnavailable
	}
	var errorRatio *float64
	if snapshot.OperationCount > 0 {
		errorRatio = monitoringcontract.Number(float64(snapshot.ErrorCount) / float64(snapshot.OperationCount))
	}
	return knownDependency(key, "cache", true, observedAt, "runtime_redis", state, errorRatio)
}

func (provider runtimeMonitoringProvider) idempotencyObservation(ctx context.Context, observedAt time.Time) (monitoringcontract.QueueObservation, monitoringcontract.DependencyObservation) {
	scope := principalmodel.NewSystemScope(principalmodel.SystemScopeRuntimeGlobal, "collect Runtime idempotency monitoring status")
	status, err := provider.sources.status.IdempotencyOperationalStatusForSystem(ctx, scope)
	if err != nil {
		return monitoringcontract.QueueObservation{
			Key: runtimeIdempotencyQueueKey, Owner: runtimeMonitoringOwner,
			Meta: monitoringcontract.UnknownMeta("runtime_idempotency", "receipts", "runtime_idempotency_snapshot_unavailable"), State: monitoringcontract.QueueStateUnknown,
		}, knownDependency(runtimeIdempotencyDependencyKey, "idempotency", true, observedAt, "runtime_idempotency", monitoringcontract.DependencyUnavailable, nil)
	}
	queueState := monitoringcontract.QueueStateStable
	dependencyState := monitoringcontract.DependencyAvailable
	if status.DuplicateSideEffects > 0 || status.ExpiredLeases > 0 || status.LeaseLost >= 5 || strings.EqualFold(status.Cleanup.State, "failed") {
		queueState, dependencyState = monitoringcontract.QueueStateNotConverging, monitoringcontract.DependencyDegraded
	} else if status.BacklogTotal > 0 && strings.EqualFold(status.Cleanup.State, "running") {
		queueState = monitoringcontract.QueueStateConverging
	}
	queue := monitoringcontract.QueueObservation{
		Key: runtimeIdempotencyQueueKey, Owner: runtimeMonitoringOwner,
		Meta:  monitoringcontract.AvailableMeta(observedAt, "runtime_idempotency", "receipts", 0),
		Depth: monitoringcontract.Number(float64(status.BacklogTotal)), State: queueState,
	}
	dependency := knownDependency(runtimeIdempotencyDependencyKey, "idempotency", true, observedAt, "runtime_idempotency", dependencyState, nil)
	return queue, dependency
}

func boundedCapacity(key, kind, source, unit, profile string, observedAt time.Time, current, limit, reserved, warningRatio, criticalRatio float64) monitoringcontract.CapacityObservation {
	effective := limit - reserved
	if current < 0 || limit <= 0 || reserved < 0 || effective <= 0 {
		return unknownCapacity(key, kind, unit, profile, "runtime_capacity_contract_invalid")
	}
	state := monitoringcontract.CapacityStateNormal
	ratio := current / effective
	switch {
	case current >= effective:
		state = monitoringcontract.CapacityStateExhausted
	case ratio >= criticalRatio:
		state = monitoringcontract.CapacityStateCritical
	case ratio >= warningRatio:
		state = monitoringcontract.CapacityStateWarning
	}
	return monitoringcontract.CapacityObservation{
		Key: key, Owner: runtimeMonitoringOwner, ResourceKind: kind,
		Meta:    monitoringcontract.AvailableMeta(observedAt, source, unit, 0),
		Current: monitoringcontract.Number(current), ConfiguredLimit: monitoringcontract.Number(limit), Reserved: monitoringcontract.Number(reserved),
		State: state, ThresholdProfile: profile,
	}.Normalize()
}

func unknownCapacity(key, kind, unit, profile, code string) monitoringcontract.CapacityObservation {
	return monitoringcontract.CapacityObservation{
		Key: key, Owner: runtimeMonitoringOwner, ResourceKind: kind,
		Meta:  monitoringcontract.UnknownMeta("runtime_snapshot", unit, code),
		State: monitoringcontract.CapacityStateUnknown, ThresholdProfile: profile,
	}
}

func notConfiguredCapacity(key, kind, unit, profile string) monitoringcontract.CapacityObservation {
	return monitoringcontract.CapacityObservation{
		Key: key, Owner: runtimeMonitoringOwner, ResourceKind: kind,
		Meta:  monitoringcontract.NotConfiguredMeta("runtime_snapshot", unit),
		State: monitoringcontract.CapacityStateUnknown, ThresholdProfile: profile,
	}
}

func knownDependency(key, kind string, required bool, observedAt time.Time, source string, state monitoringcontract.DependencyState, errorRatio *float64) monitoringcontract.DependencyObservation {
	return monitoringcontract.DependencyObservation{
		Key: key, Owner: runtimeMonitoringOwner, Kind: kind, Required: required,
		Meta: monitoringcontract.AvailableMeta(observedAt, source, "status", 0), State: state, ErrorRatio: errorRatio,
	}
}

func unknownDependency(key, kind string, required bool, source, code string) monitoringcontract.DependencyObservation {
	return monitoringcontract.DependencyObservation{
		Key: key, Owner: runtimeMonitoringOwner, Kind: kind, Required: required,
		Meta: monitoringcontract.UnknownMeta(source, "status", code), State: monitoringcontract.DependencyUnknown,
	}
}

func runtimeObservationStatus(capacities []monitoringcontract.CapacityObservation, queues []monitoringcontract.QueueObservation, dependencies []monitoringcontract.DependencyObservation) monitoringcontract.OwnerStatus {
	status := monitoringcontract.OwnerStatusHealthy
	for _, dependency := range dependencies {
		if !dependency.Required {
			continue
		}
		if dependency.Key == runtimeDatabaseDependencyKey && dependency.State == monitoringcontract.DependencyUnavailable {
			return monitoringcontract.OwnerStatusUnavailable
		}
		if dependency.State != monitoringcontract.DependencyAvailable {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, capacity := range capacities {
		if capacity.Meta.Availability != monitoringcontract.AvailabilityAvailable || capacity.State == monitoringcontract.CapacityStateWarning || capacity.State == monitoringcontract.CapacityStateCritical || capacity.State == monitoringcontract.CapacityStateExhausted {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	for _, queue := range queues {
		if queue.Meta.Availability != monitoringcontract.AvailabilityAvailable || queue.State == monitoringcontract.QueueStateGrowing || queue.State == monitoringcontract.QueueStateNotConverging {
			status = monitoringcontract.OwnerStatusDegraded
		}
	}
	return status
}

var _ modulehost.Provider = runtimeMonitoringProvider{}
var _ modulehost.TraceDetailResolver = runtimeMonitoringProvider{}
var _ runtimeWorkerMonitoringSource = (*workerplatform.Controller)(nil)
var _ runtimeDatabaseMonitoringSource = (*persistence.RuntimeStore)(nil)

// Compile-time checks keep the Runtime HTTP source bound to the same typed
// capacity snapshot used by request admission and event-stream admission.
var _ runtimeHTTPMonitoringSource = (*runtimehttp.HTTPRouter)(nil)
