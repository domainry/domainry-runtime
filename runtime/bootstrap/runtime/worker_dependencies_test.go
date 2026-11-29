package runtime

import (
	"testing"

	workerplatform "github.com/domainry/domainry-foundation/worker"
)

func TestProductionWorkerDependenciesCannotEnableFaultInjection(t *testing.T) {
	dependencies, err := newRuntimeWorkerDependencies("runtime-1", 17)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dependencies.Faults.(workerplatform.NoopFaultInjector); !ok {
		t.Fatalf("production faults=%T, want NoopFaultInjector", dependencies.Faults)
	}
	if dependencies.IDs == nil || dependencies.Random == nil || dependencies.Clock == nil {
		t.Fatalf("missing injectable dependency: %#v", dependencies)
	}
	if dependencies.Control.Snapshot().Limit != 17 {
		t.Fatalf("worker concurrency limit=%d", dependencies.Control.Snapshot().Limit)
	}
}

func TestRuntimeWorkerIdentityIsProcessScoped(t *testing.T) {
	first, err := newRuntimeWorkerDependencies("pod-a", 8)
	if err != nil {
		t.Fatal(err)
	}
	second, err := newRuntimeWorkerDependencies("pod-b", 8)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkerID.String() != "pod-a" || second.WorkerID.String() != "pod-b" || first.WorkerID == second.WorkerID {
		t.Fatalf("worker identities=%q,%q", first.WorkerID, second.WorkerID)
	}
}
