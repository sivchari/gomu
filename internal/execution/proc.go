package execution

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

const (
	// waitDelay bounds how long Wait lingers on I/O after a command is
	// cancelled, so a descendant that still holds the output pipe cannot hang
	// the run.
	waitDelay = 5 * time.Second

	// testBinaryTimeoutMargin is added to gomu's per-mutant timeout to form the
	// -timeout handed to go test. gomu kills the process tree itself at its own
	// timeout; this value only matters if gomu dies before it can.
	testBinaryTimeoutMargin = 10 * time.Second
)

// newGoCommand builds a "go" command whose whole process tree is killed when
// ctx ends, and whose build scratch space lives in tmpDir.
//
// GOTMPDIR keeps go's $WORK directory out of the shared system temp dir, where
// a killed go command would otherwise leave it behind.
func newGoCommand(ctx context.Context, dir, tmpDir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	// Environ rather than os.Environ keeps PWD in step with Dir; go resolves
	// overlay paths against it.
	cmd.Env = append(cmd.Environ(), "GOTMPDIR="+tmpDir)

	configureProcessTree(cmd)

	return cmd
}

// withTestTimeout returns extra with a default -timeout for the test binary
// prepended, unless the user already forwarded one.
//
// Go's own default (10m) would let an orphaned test binary run far longer than
// gomu's per-mutant timeout.
func withTestTimeout(extra []string, timeoutSeconds int) []string {
	if hasTimeoutFlag(extra) {
		return extra
	}

	d := time.Duration(max(timeoutSeconds, 0))*time.Second + testBinaryTimeoutMargin

	return append([]string{"-timeout=" + d.String()}, extra...)
}

// hasTimeoutFlag reports whether args set go test's -timeout flag, in any of
// -timeout, --timeout, -test.timeout forms.
func hasTimeoutFlag(args []string) bool {
	for _, arg := range args {
		name := strings.TrimLeft(arg, "-")
		if name == arg {
			continue
		}

		name, _, _ = strings.Cut(name, "=")
		if name == "timeout" || name == "test.timeout" {
			return true
		}
	}

	return false
}
