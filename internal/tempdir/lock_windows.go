package tempdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// errInvalidParameter is what OpenProcess says for a pid no process has.
const errInvalidParameter syscall.Errno = 87

// mine is true: the temporary directory of Windows is one user's own.
func mine(fs.FileInfo) bool { return true }

// hold creates the file at path, which is locked until it is closed or the
// process ends: its handle shares it with nobody.
func hold(path string) (*os.File, error) {
	f, err := open(path, syscall.CREATE_NEW)
	if err != nil {
		return nil, err
	}

	if _, err := f.WriteString("held\n"); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("tempdir: %w", err)
	}

	return f, nil
}

// grab locks the file at path if nobody holds it.
func grab(path string) (*os.File, error) {
	return open(path, syscall.OPEN_EXISTING)
}

func open(path string, disposition uint32) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, fmt.Errorf("tempdir: %w", err)
	}

	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil,
		disposition, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("tempdir: lock %s: %w", path, err)
	}

	return os.NewFile(uintptr(handle), path), nil
}

// alive reports whether there may be a process with the given pid.
func alive(pid int) bool {
	handle, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		return !errors.Is(err, errInvalidParameter)
	}

	_ = syscall.CloseHandle(handle)

	return true
}
