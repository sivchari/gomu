package execution

import (
	"fmt"
	"sync"

	"github.com/sivchari/gomu/internal/timing"
)

// Job priorities: work that finishes a mutant goes before work that only
// prepares one, so test binaries are not kept on disk while new packages are
// built.
const (
	prioRun = iota
	prioBuild
	numPrios
)

// scheduler runs jobs on a fixed number of workers. Jobs may submit further
// jobs. Lower priority numbers run first, and jobs of one priority run in the
// order they were submitted.
type scheduler struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queues  [numPrios][]func()
	pending int // jobs queued or running
	// timing records when a worker has a job.
	timing *timing.Recorder
}

func newScheduler() *scheduler {
	s := &scheduler{}
	s.cond = sync.NewCond(&s.mu)

	return s
}

// submit queues job. It may be called from inside a running job, or before run
// starts.
func (s *scheduler) submit(prio int, job func()) {
	s.mu.Lock()
	s.queues[prio] = append(s.queues[prio], job)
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
		job, ok := s.next()
		if !ok {
			return
		}

		done := s.timing.Start(timing.Job)

		s.execute(job)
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
		for p := range s.queues {
			if q := s.queues[p]; len(q) > 0 {
				job := q[0]
				s.queues[p] = q[1:]

				return job, true
			}
		}

		if s.pending == 0 {
			return nil, false
		}

		s.cond.Wait()
	}
}

// execute runs job; a panic is reported rather than taking the other jobs
// down with it.
func (s *scheduler) execute(job func()) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Printf("Warning: a mutation job panicked: %v\n", r)
		}
	}()

	job()
}
