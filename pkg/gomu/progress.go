package gomu

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

const (
	// liveEvery and plainEvery are how often the progress is written: on a
	// terminal, where one line is rewritten, and elsewhere, where every report
	// is a line of its own.
	liveEvery  = 500 * time.Millisecond
	plainEvery = 30 * time.Second

	// The time left is only estimated once tests have run for estimateAfter,
	// at least estimateTests of them or a tenth of the mutants, and a
	// quarter of the mutants of the run are decided. The mutants that are
	// built one by one come first and take far longer than the others, so an
	// estimate from the start of a run is many times too long.
	estimateTests = 20
	estimateShare = 4
	estimateAfter = 10 * time.Second
)

// progress says on standard error what a run is doing: on a terminal in one
// line that it rewrites, elsewhere in a line now and then. It writes no escape
// codes and no color. A nil progress says nothing.
type progress struct {
	w    io.Writer
	live bool
	now  func() time.Time
	// detail, if set, says what happens while no mutant has been run yet.
	detail func() string

	mu      sync.Mutex
	started time.Time
	written time.Time
	width   int // of the line on the terminal
	phase   string
	total   int // mutants of the run; zero until they are tested
	reused  int // of them, those decided by earlier runs

	done, survivors int
	ran             int       // mutants decided by running tests
	firstRan        time.Time // when the first of them was

	stop    chan struct{}
	stopped sync.WaitGroup
}

// newProgress returns a progress that writes to w. live says that w is a
// terminal.
func newProgress(w io.Writer, live bool, now func() time.Time) *progress {
	return &progress{w: w, live: live, now: now, started: now(), written: now()}
}

// startProgress returns a progress that reports by itself until it is closed,
// or nil when w is nil.
func startProgress(w io.Writer, verbose bool) *progress {
	if w == nil {
		return nil
	}

	// -v writes many lines of its own, between which no line can be rewritten.
	p := newProgress(w, !verbose && isTerminal(w), time.Now)
	p.stop = make(chan struct{})

	p.stopped.Go(func() {
		ticker := time.NewTicker(liveEvery)
		defer ticker.Stop()

		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				p.tick()
			}
		}
	})

	return p
}

// isTerminal reports whether w is a terminal that can rewrite a line.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" {
		return false
	}

	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}

	null, err := os.Stat(os.DevNull)

	return err != nil || !os.SameFile(info, null)
}

// setPhase names what the run does before it tests mutants.
func (p *progress) setPhase(phase string) {
	if p == nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.phase = phase
}

// testing starts the count of the mutants of a run, of which reused were
// decided by earlier runs, survivors of those being uncaught.
func (p *progress) testing(total, reused, survivors int) {
	if p == nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.total, p.reused, p.done, p.survivors = total, reused, reused, survivors

	if p.live {
		return
	}

	line := fmt.Sprintf("gomu: testing %s", mutants(total))
	if reused > 0 {
		line += fmt.Sprintf(" (%d reused from earlier runs)", reused)
	}

	fmt.Fprintln(p.w, line)
	p.written = p.now()
}

// decided counts the verdict of one mutant.
func (p *progress) decided(status mutation.Status) {
	if p == nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.done++

	switch status {
	case mutation.StatusSurvived, mutation.StatusNotCovered:
		p.survivors++
	case mutation.StatusKilled, mutation.StatusTimedOut:
	case mutation.StatusNotViable, mutation.StatusError:
		// Decided without a test, in no time: it says nothing about the rest.
		return
	}

	if p.ran == 0 {
		p.firstRan = p.now()
	}

	p.ran++
}

// tick writes the progress when it is time to.
func (p *progress) tick() {
	if p == nil {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	every := plainEvery
	if p.live {
		every = liveEvery
	}

	if p.now().Sub(p.written) < every {
		return
	}

	p.written = p.now()

	if p.live {
		p.drawLocked()

		return
	}

	fmt.Fprintln(p.w, p.lineLocked())
}

func (p *progress) drawLocked() {
	line := p.lineLocked()
	pad := max(p.width-len(line), 0)
	fmt.Fprintf(p.w, "\r%s%s", line, strings.Repeat(" ", pad))
	p.width = len(line)
}

func (p *progress) clearLocked() {
	if p.width == 0 {
		return
	}

	fmt.Fprintf(p.w, "\r%s\r", strings.Repeat(" ", p.width))
	p.width = 0
}

func (p *progress) lineLocked() string {
	elapsed := p.now().Sub(p.started).Round(time.Second)

	if p.total == 0 {
		return fmt.Sprintf("gomu: %s, %s", p.phase, elapsed)
	}

	noun := "survivors"
	if p.survivors == 1 {
		noun = "survivor"
	}

	line := fmt.Sprintf("gomu: testing %d/%d (%d%%), %d %s, %s",
		p.done, p.total, p.done*100/p.total, p.survivors, noun, elapsed)

	switch {
	case p.ran == 0 && p.detail != nil:
		if d := p.detail(); d != "" {
			line += ", " + d
		}
	case p.estimable():
		line += ", about " + roughly(p.now().Sub(p.firstRan)*time.Duration(p.total-p.done)/time.Duration(p.ran-1)) + " left"
	}

	return line
}

// estimable reports whether enough tests have run to say how long the rest may
// take.
func (p *progress) estimable() bool {
	enough := p.ran >= estimateTests || (p.ran > 1 && p.ran*10 >= p.total)
	far := (p.done-p.reused)*estimateShare >= p.total-p.reused

	return enough && far && p.done < p.total && p.now().Sub(p.firstRan) >= estimateAfter
}

// roughly writes a duration to the precision an estimate has.
func roughly(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", max(d.Round(10*time.Second), 10*time.Second)/time.Second)
	}

	d = d.Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm", d/time.Minute)
	}

	return fmt.Sprintf("%dh%dm", d/time.Hour, d%time.Hour/time.Minute)
}

// print calls fn, which writes other output, with the line out of the way.
func (p *progress) print(fn func()) {
	if p == nil {
		fn()

		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	drawn := p.width > 0
	p.clearLocked()
	fn()

	if drawn {
		p.drawLocked()
	}
}

// writer returns w for messages that appear while the progress runs.
func (p *progress) writer(w io.Writer) io.Writer {
	return writerFunc(func(b []byte) (n int, err error) {
		p.print(func() {
			if n, err = w.Write(b); err != nil {
				err = fmt.Errorf("failed to write a message: %w", err)
			}
		})

		return n, err
	})
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// close ends the reports and takes the line away. It may be called again.
func (p *progress) close() {
	if p == nil {
		return
	}

	if p.stop != nil {
		close(p.stop)
		p.stopped.Wait()
		p.stop = nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.clearLocked()
}
