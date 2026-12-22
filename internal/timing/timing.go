// Package timing records where the time of a run goes.
package timing

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// Job is the name of the spans during which a worker of the run is occupied,
// which say when the workers were idle. They are not listed as a phase.
const Job = "job"

// span is one stretch of work, as offsets from the start of the recording.
type span struct{ from, to time.Duration }

// Recorder collects the spans of a run. A nil Recorder records nothing. It is
// safe for concurrent use.
type Recorder struct {
	start time.Time

	mu    sync.Mutex
	spans map[string][]span
}

// New returns a Recorder whose offsets count from now.
func New() *Recorder {
	return &Recorder{start: time.Now(), spans: make(map[string][]span)}
}

// Start begins a span of the phase name, and returns what ends it.
func (r *Recorder) Start(name string) (end func()) {
	if r == nil {
		return func() {}
	}

	from := time.Since(r.start)

	return func() {
		to := time.Since(r.start)

		r.mu.Lock()
		defer r.mu.Unlock()

		r.spans[name] = append(r.spans[name], span{from, to})
	}
}

// phase is what the spans of one name add up to.
type phase struct {
	name string
	n    int
	// busy adds up the spans; wall counts the time at least one was open.
	busy, wall, from, to, longest time.Duration
}

// Write lists the phases in the order they began, with how long each was under
// way, and then how much of their time the workers spent idle.
func (r *Recorder) Write(w io.Writer, workers int) {
	if r == nil {
		return
	}

	total := time.Since(r.start)

	r.mu.Lock()
	defer r.mu.Unlock()

	var phases []phase

	for name, spans := range r.spans {
		if name != Job {
			phases = append(phases, sum(name, spans))
		}
	}

	slices.SortFunc(phases, func(a, b phase) int {
		return cmp.Or(cmp.Compare(a.from, b.from), strings.Compare(a.name, b.name))
	})

	fmt.Fprintf(w, "Timing (%s wall, %d workers):\n", seconds(total), workers)
	fmt.Fprintf(w, "  %-16s %6s %8s %8s %8s %8s %8s\n", "phase", "n", "in all", "under way", "from", "to", "longest")

	for _, p := range phases {
		fmt.Fprintf(w, "  %-16s %6d %8s %8s %8s %8s %8s\n",
			p.name, p.n, seconds(p.busy), seconds(p.wall), seconds(p.from), seconds(p.to), seconds(p.longest))
	}

	if jobs := r.spans[Job]; len(jobs) > 0 && workers > 0 {
		all := sum(Job, jobs)
		open := all.to - all.from
		full := lastFull(jobs, workers)

		fmt.Fprintf(w, "  workers idle: %s of %s; all of them were last busy at %s, %s before the last job ended\n",
			seconds(max(0, open*time.Duration(workers)-all.busy)), seconds(open*time.Duration(workers)),
			seconds(full), seconds(all.to-full))
	}
}

// sum adds up the spans of the phase name.
func sum(name string, spans []span) phase {
	sorted := slices.Clone(spans)
	slices.SortFunc(sorted, func(a, b span) int { return cmp.Compare(a.from, b.from) })

	p := phase{name: name, n: len(sorted)}
	if p.n == 0 {
		return p
	}

	p.from = sorted[0].from
	open := sorted[0].from

	for _, s := range sorted {
		p.busy += s.to - s.from
		p.longest = max(p.longest, s.to-s.from)
		p.to = max(p.to, s.to)

		if s.to > open {
			p.wall += s.to - max(s.from, open)
			open = s.to
		}
	}

	return p
}

// lastFull returns the last moment at which at least n spans were open, or the
// start of the first when there never were.
func lastFull(spans []span, n int) time.Duration {
	type edge struct {
		at   time.Duration
		step int
	}

	edges := make([]edge, 0, 2*len(spans))
	first := spans[0].from

	for _, s := range spans {
		edges = append(edges, edge{s.from, 1}, edge{s.to, -1})
		first = min(first, s.from)
	}

	// A span that ends when another begins does so first.
	slices.SortFunc(edges, func(a, b edge) int { return cmp.Or(cmp.Compare(a.at, b.at), a.step-b.step) })

	open, last := 0, first

	for _, e := range edges {
		if e.step < 0 && open >= n {
			last = e.at
		}

		open += e.step
	}

	return last
}

func seconds(d time.Duration) string {
	return fmt.Sprintf("%.1fs", d.Seconds())
}
