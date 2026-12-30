//go:build windows

package blobstore

import (
	"context"
	"golang.org/x/sys/windows"

	"github.com/domainry/domainry-runtime/pkg/runtimefile"
)

func (s *LocalStore) Capacity(ctx context.Context) (runtimefile.StorageCapacitySnapshot, error) {
	var zero runtimefile.StorageCapacitySnapshot
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if s == nil || s.root == "" {
		return zero, runtimefile.ErrStorageCapacityUnavailable
	}
	path, err := windows.UTF16PtrFromString(s.root)
	if err != nil {
		return zero, err
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(path, &available, &total, &free); err != nil {
		return zero, err
	}
	if free > total || available > free {
		return zero, runtimefile.ErrStorageCapacityUnavailable
	}
	return runtimefile.StorageCapacitySnapshot{TotalBytes: total, UsedBytes: total - free, AvailableBytes: available, ReservedBytes: free - available}, nil
}

var _ runtimefile.StorageCapacitySource = (*LocalStore)(nil)
