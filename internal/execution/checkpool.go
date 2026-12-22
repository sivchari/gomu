package execution

import (
	"sync"
	"sync/atomic"
)

// checkPool runs the compile checks of a run on goroutines of its own.
//
// A check is in-process CPU work (a go/types pass over the package), while the
// scheduler's workers bound the test processes and builds a run starts. Sharing
// one limit would let --workers 2 keep all but two cores idle while thousands
// of mutants are checked, so the pool is sized by the caller (the run uses
// runtime.GOMAXPROCS) and does not touch the scheduler's queue.
//
// The pool is only a way to run tasks in order on a fixed number of
// goroutines. The scheduler is kept running while checks are outstanding with
// scheduler.hold, so the build a finished check queues is never lost.
type checkPool struct {
	wg sync.WaitGroup
}

// start runs tasks on at most parallel goroutines and returns at once. Tasks
// are taken in order, so the first package's checks finish first and its build
// can start while later packages are still being checked. A task must not
// panic; wrap it if it can.
func (p *checkPool) start(parallel int, tasks []func()) {
	var next atomic.Int64

	for range min(max(parallel, 1), len(tasks)) {
		p.wg.Go(func() {
			for {
				i := int(next.Add(1)) - 1
				if i >= len(tasks) {
					return
				}

				tasks[i]()
			}
		})
	}
}

// wait blocks until every goroutine start launched has returned.
func (p *checkPool) wait() {
	p.wg.Wait()
}
