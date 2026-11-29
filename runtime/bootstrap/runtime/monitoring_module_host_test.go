package runtime

import (
	"context"
	"errors"
	"testing"
	"time"

	monitoringcontract "github.com/domainry/domainry-monitoring-sdk/contract"
	deploymentmodel "github.com/domainry/domainry-runtime/runtime/domain/deployment/model"
)

type runtimeMonitoringStatusStub struct {
	storageErr   error
	migration    deploymentmodel.MigrationStatus
	migrationErr error
}

func (stub runtimeMonitoringStatusStub) MonitoringStorageStatus(context.Context) (map[string]any, error) {
	return map[string]any{"ping": "ok"}, stub.storageErr
}

func (stub runtimeMonitoringStatusStub) MonitoringMigrationStatus(context.Context) (deploymentmodel.MigrationStatus, error) {
	return stub.migration, stub.migrationErr
}

func TestRuntimeMonitoringProviderPublishesTypedOwnerFacts(t *testing.T) {
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	provider := newRuntimeMonitoringProvider(runtimeMonitoringStatusStub{migration: deploymentmodel.MigrationStatus{Current: true}})
	provider.now = func() time.Time { return at }
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = observation.Validate(); err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusHealthy || len(observation.Capacities) != 1 || observation.Capacities[0].Meta.Availability != monitoringcontract.AvailabilityUnknown || len(observation.Dependencies) != 2 {
		t.Fatalf("observation=%+v", observation)
	}
}

func TestRuntimeMonitoringProviderDegradesWithoutLeakingOwnerErrors(t *testing.T) {
	provider := newRuntimeMonitoringProvider(runtimeMonitoringStatusStub{
		storageErr: errors.New("database password must not escape"), migration: deploymentmodel.MigrationStatus{Current: false},
	})
	observation, err := provider.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if observation.Status != monitoringcontract.OwnerStatusDegraded || observation.Dependencies[0].State != monitoringcontract.DependencyDegraded || observation.Dependencies[1].State != monitoringcontract.DependencyUnavailable {
		t.Fatalf("observation=%+v", observation)
	}
}
