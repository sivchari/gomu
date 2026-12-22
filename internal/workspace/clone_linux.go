package workspace

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// ficlone is the FICLONE request of ioctl, which the syscall package does not
// name. It is the same on every architecture gomu is built for.
const ficlone = 0x40049409

// cloneFile makes dst a clone of the file src, which shares its blocks until
// one of them is written, where the file system can, such as btrfs and XFS.
func cloneFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("clone %s: %w", src, err)
	}

	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return fmt.Errorf("clone %s: %w", src, err)
	}

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return fmt.Errorf("clone %s: %w", dst, err)
	}

	defer func() { err = errors.Join(err, out.Close()) }()

	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, out.Fd(), ficlone, in.Fd()); errno != 0 {
		return fmt.Errorf("clone %s: %w", src, errno)
	}

	if err := out.Chmod(info.Mode().Perm()); err != nil {
		return fmt.Errorf("clone %s: %w", dst, err)
	}

	if err := os.Chtimes(dst, info.ModTime(), info.ModTime()); err != nil {
		return fmt.Errorf("clone %s: %w", dst, err)
	}

	return nil
}
