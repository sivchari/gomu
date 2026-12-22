//go:build !unix && !windows

package execution

import (
	"os"
	"os/exec"
)

// isolate only bounds Wait where process trees cannot be killed: cancelling the
// context kills the process itself, as exec.CommandContext does.
func isolate(cmd *exec.Cmd) { cmd.WaitDelay = killDelay }

// killGroup does nothing without process groups.
func killGroup(_ *exec.Cmd) error { return nil }

// endingSignal returns "": signals are not looked at here.
func endingSignal(_ *os.ProcessState) string { return "" }
