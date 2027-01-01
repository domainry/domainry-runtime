//go:build !darwin && !linux

package reviewdata

import (
	"errors"
	"os"
)

func lockExclusive(*os.File) error {
	return errors.New("本地演示目录锁仅支持 macOS 和 Linux")
}

func singleLink(os.FileInfo) bool { return false }
