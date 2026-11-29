//go:build windows

package blobstore

import (
	"context"

	"github.com/domainry/domainry-runtime/pkg/runtimefile"
)

func (*LocalStore) Capacity(context.Context) (runtimefile.StorageCapacitySnapshot, error) {
	return runtimefile.StorageCapacitySnapshot{}, runtimefile.ErrStorageCapacityUnavailable
}

var _ runtimefile.StorageCapacitySource = (*LocalStore)(nil)
