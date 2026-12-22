//go:build !darwin && !linux && !windows

package execution

// physicalMemory returns 0: the memory of the machine is not asked for here.
func physicalMemory() int64 { return 0 }
