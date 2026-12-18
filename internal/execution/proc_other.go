//go:build !unix

package execution

import "os/exec"

// isolate is a no-op where process groups are not available: cancelling the
// context kills the process itself, as exec.CommandContext does.
func isolate(_ *exec.Cmd) {}

// killGroup does nothing without process groups.
func killGroup(_ *exec.Cmd) error { return nil }
