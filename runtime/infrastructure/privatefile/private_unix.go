//go:build !windows

// Package privatefile handles platform-specific permissions for sensitive files.
package privatefile

import "os"

func CreateTemp(dir, pattern string) (*os.File, error) { return os.CreateTemp(dir, pattern) }
func PrivateDirectory(_ string, info os.FileInfo) bool { return info.Mode().Perm()&0o022 == 0 }
func PrivateFile(_ string, info os.FileInfo) bool      { return info.Mode().Perm() == 0o600 }
func RestrictDirectory(path string) error              { return os.Chmod(path, 0o700) }
