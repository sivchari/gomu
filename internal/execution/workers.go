package execution

import (
	"runtime"
	"sync"
)

// DefaultWorkers is how many test processes a run starts at once unless told
// otherwise: one for each CPU gomu may use, and no more than the physical
// memory holds when each takes the least a mutant is given.
func DefaultWorkers() int {
	return defaultWorkers(runtime.GOMAXPROCS(0), physicalMemory())
}

// defaultWorkers is DefaultWorkers for a machine with cpus and memory bytes;
// memory is zero when it is not known.
func defaultWorkers(cpus int, memory int64) int {
	if memory > 0 {
		cpus = int(min(int64(cpus), memory/memoryMin))
	}

	return max(cpus, 1)
}

// memoryGate keeps the bounds on memory of the test processes that run at once
// from adding up to more than the machine has. The zero value of total sets no
// limit.
type memoryGate struct {
	total int64

	mu   sync.Mutex
	free sync.Cond
	used int64
}

func newMemoryGate(total int64) *memoryGate {
	g := &memoryGate{total: total}
	g.free.L = &g.mu

	return g
}

// acquire waits until a process that may hold bytes of memory can start, and
// returns what gives that back. A process that may hold more than the machine
// has runs when no other does.
func (g *memoryGate) acquire(bytes int64) func() {
	if g == nil || g.total <= 0 {
		return func() {}
	}

	bytes = max(bytes, memoryMin)

	g.mu.Lock()
	defer g.mu.Unlock()

	for g.used > 0 && g.used+bytes > g.total {
		g.free.Wait()
	}

	g.used += bytes

	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()

		g.used -= bytes
		g.free.Broadcast()
	}
}
