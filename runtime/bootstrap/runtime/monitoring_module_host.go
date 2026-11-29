package runtime

import (
	"context"
	"errors"
	"time"

	monitoringsdk "github.com/domainry/domainry-monitoring-sdk"
	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	"github.com/domainry/domainry-monitoring-sdk/modulehost"
	deploymentapplication "github.com/domainry/domainry-runtime/runtime/application/deployment"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
)

const runtimeMonitoringOwner = "runtime"

type monitoringModuleHost struct {
	identity  monitoringcontract.Identity
	providers []modulehost.Provider
}

func newMonitoringModuleHost(status *deploymentapplication.DeploymentRuntimeStatusApplicationService, projectKey, schemaVersion string, providers ...modulehost.Provider) monitoringModuleHost {
	registered := make([]modulehost.Provider, 0, len(providers)+1)
	registered = append(registered, newRuntimeMonitoringProvider(status))
	registered = append(registered, providers...)
	return monitoringModuleHost{
		identity:  monitoringcontract.Identity{ServiceName: "domainry-runtime", TemplateID: projectKey, TemplateVersion: schemaVersion},
		providers: registered,
	}
}

func (host monitoringModuleHost) Identity() monitoringcontract.Identity { return host.identity }

func (host monitoringModuleHost) Providers() []modulehost.Provider {
	return append([]modulehost.Provider(nil), host.providers...)
}

type runtimeMonitoringStatus interface {
	MonitoringStorageStatus(context.Context) (map[string]any, error)
	MonitoringMigrationStatus(context.Context) (deploymentmodel.MigrationStatus, error)
}

type runtimeMonitoringProvider struct {
	status     runtimeMonitoringStatus
	descriptor monitoringcontract.OwnerDescriptor
	now        func() time.Time
}

func newRuntimeMonitoringProvider(status runtimeMonitoringStatus) runtimeMonitoringProvider {
	return runtimeMonitoringProvider{
		status: status,
		descriptor: monitoringcontract.SealOwnerDescriptor(monitoringcontract.OwnerDescriptor{
			Owner: runtimeMonitoringOwner, Module: "runtime", Service: "domainry-runtime", Topology: "module", FreshnessSeconds: 60,
			CapacityKeys: []string{"runtime.http_in_flight"}, QueueKeys: []string{},
			DependencyKeys: []string{"runtime.migration", "runtime.storage"}, SLOKeys: []string{}, ControlKeys: []string{},
		}),
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (provider runtimeMonitoringProvider) Descriptor() monitoringcontract.OwnerDescriptor {
	return provider.descriptor
}

func (provider runtimeMonitoringProvider) Observe(ctx context.Context) (monitoringcontract.OwnerObservation, error) {
	if provider.status == nil {
		return monitoringcontract.OwnerObservation{}, errors.New("runtime monitoring status is required")
	}
	observedAt := provider.now().UTC()
	storageState := monitoringcontract.DependencyAvailable
	if _, err := provider.status.MonitoringStorageStatus(ctx); err != nil {
		storageState = monitoringcontract.DependencyUnavailable
	}
	migrationState := monitoringcontract.DependencyAvailable
	migration, migrationErr := provider.status.MonitoringMigrationStatus(ctx)
	if migrationErr != nil {
		migrationState = monitoringcontract.DependencyUnavailable
	} else if !migration.Current {
		migrationState = monitoringcontract.DependencyDegraded
	}
	status := monitoringcontract.OwnerStatusHealthy
	if storageState != monitoringcontract.DependencyAvailable || migrationState != monitoringcontract.DependencyAvailable {
		status = monitoringcontract.OwnerStatusDegraded
	}
	return monitoringcontract.OwnerObservation{
		Descriptor: provider.descriptor, ObservedAt: observedAt, Status: status,
		Capacities: []monitoringcontract.CapacityObservation{{
			Key: "runtime.http_in_flight", Owner: runtimeMonitoringOwner, ResourceKind: "concurrency",
			Meta:  monitoringcontract.UnknownMeta("runtime_counter", "count", "runtime_capacity_snapshot_unavailable"),
			State: monitoringcontract.CapacityStateUnknown, ThresholdProfile: "runtime.concurrency",
		}},
		Queues: []monitoringcontract.QueueObservation{},
		Dependencies: []monitoringcontract.DependencyObservation{
			{Key: "runtime.migration", Owner: runtimeMonitoringOwner, Kind: "schema", Required: true, Meta: monitoringcontract.AvailableMeta(observedAt, "owner_query", "status", 0), State: migrationState},
			{Key: "runtime.storage", Owner: runtimeMonitoringOwner, Kind: "database", Required: true, Meta: monitoringcontract.AvailableMeta(observedAt, "owner_query", "status", 0), State: storageState},
		},
		SLOInputs: []monitoringcontract.SLOInput{}, Controls: []monitoringcontract.ControlDescriptor{},
	}, nil
}

var _ modulehost.Host = monitoringModuleHost{}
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
