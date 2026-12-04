//go:build !windows

package config

import "os"

// Rename is os.Rename: other systems let a file open elsewhere be
// replaced.
func Rename(from, to string) error { return os.Rename(from, to) }

// ReadFile is os.ReadFile, for the same reason.
func ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
