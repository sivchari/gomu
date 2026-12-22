package results

import (
	"errors"
	"fmt"
	"syscall"
	"time"
)

// sharingViolation is ERROR_SHARING_VIOLATION: another handle keeps the file
// to itself.
const sharingViolation syscall.Errno = 32

const (
	lockRetry = 2 * time.Millisecond
	// lockWait bounds the wait: the lock is held only while a file is written.
	lockWait = 30 * time.Second
)

// lockFile waits for the exclusive lock of the file at path, which it creates
// if needed, and returns what releases it. The lock is a handle that shares
// the file with nobody.
func lockFile(path string) (func(), error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("failed to name %s: %w", path, err)
	}

	deadline := time.Now().Add(lockWait)

	for {
		handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
			syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return func() { _ = syscall.CloseHandle(handle) }, nil
		}

		if !errors.Is(err, sharingViolation) || time.Now().After(deadline) {
			return nil, fmt.Errorf("failed to lock %s: %w", path, err)
		}

		time.Sleep(lockRetry)
	}
}
