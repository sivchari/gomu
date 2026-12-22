//go:build !unix && !windows

package execution

import "os/exec"

// isolate only bounds Wait where process trees cannot be killed: cancelling the
// context kills the process itself, as exec.CommandContext does.
func isolate(cmd *exec.Cmd) { cmd.WaitDelay = killDelay }

// killGroup does nothing without process groups.
func killGroup(_ *exec.Cmd) error { return nil }
