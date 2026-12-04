package config

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const errorSharingViolation syscall.Errno = 32 // ERROR_SHARING_VIOLATION

// retry calls f again for a while when Windows refuses it because another
// process has the file open: Fumi replacing a file while one of fumi's
// commands reads it, or the other way round. So does Go's own
// cmd/internal/robustio.
func retry(f func() error) error {
	start := time.Now()
	for wait := time.Millisecond; ; wait *= 2 {
		err := f()
		var errno syscall.Errno
		if err == nil || !errors.As(err, &errno) || errno != syscall.ERROR_ACCESS_DENIED && errno != errorSharingViolation ||
			time.Since(start) > 2*time.Second {
			return err
		}
		time.Sleep(min(wait, 100*time.Millisecond))
	}
}

// Rename renames a file as os.Rename does, waiting out another process
// that has the destination open.
func Rename(from, to string) error {
	return retry(func() error { return os.Rename(from, to) })
}

// ReadFile reads a file as os.ReadFile does, waiting out another process
// that is replacing it.
func ReadFile(path string) ([]byte, error) {
	var b []byte
	err := retry(func() error {
		var err error
		b, err = os.ReadFile(path)
		return err
	})
	return b, err
}
