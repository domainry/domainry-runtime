package runtime

import (
	"fmt"

	workerplatform "github.com/domainry/domainry-foundation/worker"
)

func newRuntimeWorkerDependencies(instanceID string, concurrencyLimit int) (workerplatform.Dependencies, error) {
	workerID, err := workerplatform.NewWorkerID(instanceID)
	if err != nil {
		return workerplatform.Dependencies{}, fmt.Errorf("create Runtime worker identity: %w", err)
	}
	return workerplatform.NewDependencies(workerID, concurrencyLimit), nil
}
