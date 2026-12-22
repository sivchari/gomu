package execution

import (
	"syscall"
	"unsafe"
)

// memoryStatus is MEMORYSTATUSEX of Windows.
type memoryStatus struct {
	length, load                                  uint32
	totalPhys, availPhys, totalPage, availPage    uint64
	totalVirtual, availVirtual, availExtendedVirt uint64
}

// physicalMemory returns the memory of the machine in bytes, or 0.
func physicalMemory() int64 {
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")
	if proc.Find() != nil {
		return 0
	}

	var status memoryStatus

	status.length = uint32(unsafe.Sizeof(status))

	if ok, _, _ := proc.Call(uintptr(unsafe.Pointer(&status))); ok == 0 { //nolint:gosec // The pointer of a system call.
		return 0
	}

	return int64(status.totalPhys) //nolint:gosec // No machine has 8 EiB.
}
