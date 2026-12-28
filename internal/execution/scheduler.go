package execution

import (
	"fmt"
	"slices"
	"sync"

	"github.com/sivchari/gomu/internal/timing"
)

type job struct {
	mutants int
	run     func()
}

// Each job runs one package, so a worker never waits for another worker
// running the same tests. Start larger packages first to keep workers busy.
type scheduler struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []job
	pending int // jobs queued or running
	// timing records when a worker has a job.
	timing *timing.Recorder
}

func newScheduler() *scheduler {
	s := &scheduler{}
	s.cond = sync.NewCond(&s.mu)

	return s
}

// submit queues a package behind those with at least as many mutants.
func (s *scheduler) submit(mutants int, run func()) {
	s.mu.Lock()

	at, _ := slices.BinarySearchFunc(s.queue, mutants, func(queued job, n int) int {
		if queued.mutants >= n {
			return -1
		}

		return 1
	})
	s.queue = slices.Insert(s.queue, at, job{mutants: mutants, run: run})
	s.pending++
	s.mu.Unlock()
	s.cond.Broadcast()
}

// run executes the jobs on workers goroutines and returns when none is queued
// or running.
func (s *scheduler) run(workers int) {
	var wg sync.WaitGroup

	for range max(workers, 1) {
		wg.Go(s.work)
	}

	wg.Wait()
}

func (s *scheduler) work() {
	for {
		run, ok := s.next()
		if !ok {
			return
		}

		done := s.timing.Start(timing.Job)

		s.execute(run)
		done()
		s.release()
	}
}

// hold counts work that happens outside the scheduler as pending, so run does
// not return while it may still submit jobs. Every hold must be followed by
// one release, after the last job the work submits.
func (s *scheduler) hold() {
	s.mu.Lock()
	s.pending++
	s.mu.Unlock()
}

// release ends a hold, or accounts for a job that has finished.
func (s *scheduler) release() {
	s.mu.Lock()
	s.pending--

	if s.pending == 0 {
		s.cond.Broadcast()
	}

	s.mu.Unlock()
}

// next blocks until a job is available, or reports false once everything is
// done.
func (s *scheduler) next() (func(), bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for {
		if len(s.queue) > 0 {
			run := s.queue[0].run
			s.queue = s.queue[1:]

			return run, true
		}

		if s.pending == 0 {
			return nil, false
		}

		s.cond.Wait()
	}
}

// execute runs run; a panic is reported rather than taking the other jobs
// down with it.
func (s *scheduler) execute(run func()) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("Warning: a mutation job panicked: %v\n", r)
		}
	}()

	run()
}
