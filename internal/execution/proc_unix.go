//go:build unix

package execution

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// configureProcessTree starts cmd in its own process group and makes
// cancellation SIGKILL the whole group, so the test binary that go test spawns
// dies with it instead of being re-parented to init.
//
// A separate group also stops the terminal's Ctrl-C from reaching the child,
// which is why the caller must cancel the context on SIGINT.
func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, syscall.ESRCH):
			return os.ErrProcessDone
		default:
			return fmt.Errorf("kill process group %d: %w", cmd.Process.Pid, err)
		}
	}
	cmd.WaitDelay = waitDelay
}
