//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package tempdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// hold creates the file at path, which is locked until it is closed or the
// process ends.
func hold(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("tempdir: %w", err)
	}

	// Waits for a Sweep that looks at the file, which leaves it for being empty.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("tempdir: lock %s: %w", path, err)
	}

	if _, err := f.WriteString("held\n"); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("tempdir: %w", err)
	}

	return f, nil
}

// euid is os.Geteuid, or what a test puts in its place.
var euid = os.Geteuid

// mine reports whether the file info describes belongs to the effective user.
func mine(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(stat.Uid) == euid()
}

// grab locks the file at path, which is no symbolic link, if nobody holds it.
func grab(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("tempdir: %w", err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("tempdir: lock %s: %w", path, err)
	}

	return f, nil
}

// alive reports whether there may be a process with the given pid.
func alive(pid int) bool {
	return !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}
