//go:build darwin || linux || windows

package execution

import "testing"

func TestPhysicalMemory_IsKnown(t *testing.T) {
	t.Parallel()

	if got := physicalMemory(); got < 256<<20 {
		t.Errorf("physicalMemory() = %d", got)
	}
}
