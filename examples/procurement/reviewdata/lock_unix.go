//go:build darwin || linux

package reviewdata

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func lockExclusive(dir *os.File) error {
	return unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}

func singleLink(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
