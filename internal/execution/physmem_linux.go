package execution

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// physicalMemory returns the memory in bytes that the machine has, or that the
// control group gomu runs in allows if that is less, or 0.
func physicalMemory() int64 {
	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err != nil {
		return 0
	}

	total := int64(uint64(info.Totalram) * uint64(info.Unit)) //nolint:gosec,unconvert // The fields are narrower on some architectures.

	if data, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if limit, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64); err == nil && limit > 0 {
			total = min(total, limit)
		}
	}

	return total
}
