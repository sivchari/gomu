//go:build !unix && !windows

package execution

import "os/exec"

// configureProcessTree only bounds Wait on platforms without process groups;
// cancellation kills cmd itself.
func configureProcessTree(cmd *exec.Cmd) {
	cmd.WaitDelay = waitDelay
}
