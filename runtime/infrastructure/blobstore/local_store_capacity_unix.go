//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package blobstore

import (
	"context"
	"fmt"
	"math"

	"golang.org/x/sys/unix"

	"github.com/domainry/domainry-runtime/pkg/runtimefile"
)

func (s *LocalStore) Capacity(ctx context.Context) (runtimefile.StorageCapacitySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return runtimefile.StorageCapacitySnapshot{}, err
	}
	if s == nil || s.root == "" {
		return runtimefile.StorageCapacitySnapshot{}, runtimefile.ErrStorageCapacityUnavailable
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(s.root, &stat); err != nil {
		return runtimefile.StorageCapacitySnapshot{}, fmt.Errorf("read local blob filesystem capacity: %w", err)
	}
	if stat.Bsize <= 0 || stat.Bfree > stat.Blocks || stat.Bavail > stat.Bfree {
		return runtimefile.StorageCapacitySnapshot{}, runtimefile.ErrStorageCapacityUnavailable
	}
	blockSize := uint64(stat.Bsize)
	if stat.Blocks > math.MaxUint64/blockSize {
		return runtimefile.StorageCapacitySnapshot{}, runtimefile.ErrStorageCapacityUnavailable
	}
	used := (stat.Blocks - stat.Bfree) * blockSize
	reserved := (stat.Bfree - stat.Bavail) * blockSize
	available := stat.Bavail * blockSize
	return runtimefile.StorageCapacitySnapshot{
		UsedBytes: used, ReservedBytes: reserved, AvailableBytes: available, TotalBytes: stat.Blocks * blockSize,
	}, nil
}

var _ runtimefile.StorageCapacitySource = (*LocalStore)(nil)
