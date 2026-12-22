package execution

import (
	"encoding/binary"
	"syscall"
)

// physicalMemory returns the memory of the machine in bytes, or 0.
func physicalMemory() int64 {
	value, err := syscall.Sysctl("hw.memsize")
	if err != nil || len(value) > 8 {
		return 0
	}

	// Sysctl takes the value for a string and drops a last zero byte.
	var raw [8]byte

	copy(raw[:], value)

	return int64(binary.LittleEndian.Uint64(raw[:])) //nolint:gosec // No machine has 8 EiB.
}
