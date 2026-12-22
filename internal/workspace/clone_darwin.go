package workspace

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	// sysClonefileat and atCurrentDir are SYS_CLONEFILEAT and AT_FDCWD of
	// macOS, which the syscall package does not name.
	sysClonefileat = 462
	atCurrentDir   = -2
)

// cloneFile makes dst a clone of the file src, which shares its blocks until
// one of them is written. APFS keeps the permissions and the time.
func cloneFile(src, dst string) error {
	from, err := syscall.BytePtrFromString(src)
	if err != nil {
		return fmt.Errorf("clone %s: %w", src, err)
	}

	to, err := syscall.BytePtrFromString(dst)
	if err != nil {
		return fmt.Errorf("clone %s: %w", dst, err)
	}

	cwd := atCurrentDir

	// clonefile has no wrapper in syscall, and golang.org/x/sys is not a
	// dependency.
	_, _, errno := syscall.Syscall6(sysClonefileat,
		uintptr(cwd), uintptr(unsafe.Pointer(from)), //nolint:gosec // The pointers of a system call.
		uintptr(cwd), uintptr(unsafe.Pointer(to)), 0, 0) //nolint:gosec // The pointers of a system call.
	if errno != 0 {
		return fmt.Errorf("clone %s: %w", src, errno)
	}

	return nil
}
