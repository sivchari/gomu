package execution

import (
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// TestCheckPool_RunsEveryTaskOnceInOrder verifies that each task runs exactly
// once and that tasks are started in the order they were given.
func TestCheckPool_RunsEveryTaskOnceInOrder(t *testing.T) {
	t.Parallel()

	const n = 200

	var (
		mu      sync.Mutex
		started []int
		count   [n]atomic.Int64
	)

	tasks := make([]func(), n)
	for i := range tasks {
		tasks[i] = func() {
			mu.Lock()

			started = append(started, i)

			mu.Unlock()

			count[i].Add(1)
		}
	}

	var p checkPool

	p.start(1, tasks)
	p.wait()

	for i := range count {
		if got := count[i].Load(); got != 1 {
			t.Errorf("task %d ran %d times", i, got)
		}
	}

	for i, got := range started {
		if got != i {
			t.Fatalf("task %d was the %dth to start", got, i)
		}
	}
}

// TestCheckPool_RunsParallelTasksAtOnce verifies that parallel tasks run at
// the same time, and never more.
func TestCheckPool_RunsParallelTasksAtOnce(t *testing.T) {
	t.Parallel()

	const parallel = 4

	var (
		running, peak atomic.Int64
		arrived       sync.WaitGroup
		release       = make(chan struct{})
	)

	arrived.Add(parallel)

	tasks := make([]func(), 5*parallel)
	for i := range tasks {
		tasks[i] = func() {
			n := running.Add(1)

			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}

			// The first parallel tasks wait for each other, which only
			// works if they run at the same time.
			if i < parallel {
				arrived.Done()
				<-release
			}

			running.Add(-1)
		}
	}

	var p checkPool

	p.start(parallel, tasks)

	allIn := make(chan struct{})

	go func() {
		arrived.Wait()
		close(allIn)
	}()

	select {
	case <-allIn:
	case <-time.After(patience):
		close(release)
		p.wait()
		t.Fatalf("only %d tasks ran at once, want %d", peak.Load(), parallel)
	}

	close(release)
	p.wait()

	if got := peak.Load(); got != parallel {
		t.Errorf("%d tasks ran at once, want %d", got, parallel)
	}
}

// TestCheckPool_WaitReturnsAfterTheLastTask verifies that wait does not return
// while a task is still running.
func TestCheckPool_WaitReturnsAfterTheLastTask(t *testing.T) {
	t.Parallel()

	var done atomic.Int64

	tasks := make([]func(), 8)
	for i := range tasks {
		tasks[i] = func() {
			time.Sleep(10 * time.Millisecond)
			done.Add(1)
		}
	}

	var p checkPool

	p.start(3, tasks)
	p.wait()

	if got := done.Load(); got != int64(len(tasks)) {
		t.Errorf("%d tasks finished when wait returned, want %d", got, len(tasks))
	}
}

// TestCheckPool_NoTasks verifies that an empty pool starts nothing and does
// not block.
func TestCheckPool_NoTasks(t *testing.T) {
	t.Parallel()

	var p checkPool

	p.start(4, nil)
	p.wait()
}

// TestScheduler_HoldKeepsRunWaiting verifies that run does not return while a
// hold is outstanding, and still runs a job submitted before the hold ends.
func TestScheduler_HoldKeepsRunWaiting(t *testing.T) {
	t.Parallel()

	s := newScheduler()
	s.hold()

	var ran atomic.Bool

	finished := make(chan struct{})

	go func() {
		s.run(2)
		close(finished)
	}()

	select {
	case <-finished:
		t.Fatal("run returned while a hold was outstanding")
	case <-time.After(50 * time.Millisecond):
	}

	s.submit(1, func() { ran.Store(true) })
	s.release()

	select {
	case <-finished:
	case <-time.After(patience):
		t.Fatal("run did not return after the hold was released")
	}

	if !ran.Load() {
		t.Error("the job submitted before the release did not run")
	}
}

func TestScheduler_RunsLargerPackagesFirst(t *testing.T) {
	t.Parallel()

	s := newScheduler()

	var got []string

	add := func(mutants int, name string) {
		s.submit(mutants, func() { got = append(got, name) })
	}

	add(1, "short")
	add(9, "long")
	add(1, "short again")
	add(5, "middle")
	s.run(1)

	want := []string{"long", "middle", "short", "short again"}
	if !slices.Equal(got, want) {
		t.Errorf("ran %v, want %v", got, want)
	}
}

func TestScheduler_RunsDifferentPackagesAtOnce(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		s := newScheduler()
		started := make(chan struct{}, 2)

		release := make(chan struct{})
		defer close(release)

		for range 2 {
			s.submit(1, func() {
				started <- struct{}{}

				<-release
			})
		}

		go s.run(2)

		synctest.Wait()

		if len(started) != 2 {
			t.Error("the two packages did not run together")
		}
	})
}
