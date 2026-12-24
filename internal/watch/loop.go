package watch

import (
	"context"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// Source says what the watched files hold. Scanner is one.
type Source interface {
	// Scan returns the watched files as they are now.
	Scan() State
	// Add watches more files and returns those that are new, as they are now.
	Add(paths []string) State
}

const (
	// scanShare keeps the time spent scanning to one part in scanShare of a
	// large tree, and maxPace keeps a save from waiting for longer than that.
	scanShare = 50
	maxPace   = 2 * time.Second
	// echoLimit is after how many passes in a row, during which a file
	// changed, it is taken to be written by the tests themselves.
	echoLimit = 3
)

// Loop runs a pass, and another one each time the watched files change.
type Loop struct {
	Source Source
	// Pass does the work for the files as they are now. changed are those that
	// differ from what the pass before started with. Its result may depend on
	// files the Source does not know: it calls add with them before it reads
	// them, so that what they held then is what later saves are compared with.
	// It has to return soon after ctx ends.
	Pass func(ctx context.Context, changed []string, add func(paths []string))
	// After is time.After, or the clock of a test.
	After func(time.Duration) <-chan time.Time
	// Poll is how often the files are scanned. Once they have changed, a pass
	// starts when they stay the same for Settle.
	Poll, Settle time.Duration
}

// pass is a running call of Loop.Pass.
type pass struct {
	cancel    context.CancelFunc
	adds      chan addition
	done      chan struct{}
	changed   []string
	cancelled bool
}

// addition is a call of the add of a pass, which returns once done is closed.
type addition struct {
	paths []string
	done  chan struct{}
}

func (l *Loop) start(ctx context.Context, changed []string) *pass {
	ctx, cancel := context.WithCancel(ctx)
	p := &pass{cancel: cancel, adds: make(chan addition), done: make(chan struct{}), changed: changed}

	// The Source is left to Run, which scans it while the pass runs.
	add := func(paths []string) {
		a := addition{paths: paths, done: make(chan struct{})}

		select {
		case p.adds <- a:
			<-a.done
		// Run waits for a pass it has cancelled without answering it.
		case <-ctx.Done():
		}
	}

	go func() {
		defer close(p.done)

		l.Pass(ctx, changed, add)
	}()

	return p
}

// Run runs passes, never two at once, until ctx ends, and returns once the
// last one has.
//
// Saving or removing a Go file or a module file that the running pass started
// with, outside testdata, cancels the pass, which is then run again. Other
// changes wait for it to end, since tests may write files while they run: some
// make a Go file of their own and remove it again, which is no change then.
func (l *Loop) Run(ctx context.Context) {
	var (
		seen  = l.Source.Scan() // as of the last scan
		base  = seen            // what the last pass started with
		due   []string          // what a cancelled pass was started for
		again bool              // a pass was cancelled and is to be run again
		echo  = make(map[string]int)
		// fastest is what a scan costs: a slow one says that the machine was
		// busy, which the running pass is likely to be why.
		fastest time.Duration
	)

	running := l.start(ctx, nil)

	for {
		var (
			adds <-chan addition
			done <-chan struct{}
		)

		if running != nil {
			adds, done = running.adds, running.done
		}

		wait := l.Poll
		if again || (running == nil && len(base.Diff(seen)) > 0) {
			wait = l.Settle
		}

		select {
		case <-ctx.Done():
			if running != nil {
				running.cancel()
				<-running.done
			}

			return
		case a := <-adds:
			// The pass has not read the new ones yet, so they are no change.
			added := l.Source.Add(a.paths)
			base, seen = merged(base, added), merged(seen, added)

			close(a.done)
		case <-done:
			running.cancel()

			if !running.cancelled {
				base = absorbEchoes(base, l.Source.Scan(), echo)
			}

			running = nil
		case <-l.After(pace(wait, fastest)):
			started := time.Now()
			now := l.Source.Scan()

			if took := time.Since(started); fastest == 0 || took < fastest {
				fastest = took
			}

			quiet := len(seen.Diff(now)) == 0
			seen = now
			changed := base.Diff(now)

			switch {
			case running != nil:
				outdates := func(name string) bool {
					_, known := base[name]

					return known && interrupts(name)
				}

				if !running.cancelled && slices.ContainsFunc(changed, outdates) {
					running.cancel()
					running.cancelled, again = true, true
					due = running.changed
				}
			case quiet && (again || len(changed) > 0):
				changed = slices.Concat(due, changed)
				slices.Sort(changed)

				running = l.start(ctx, slices.Compact(changed))
				base, due, again = now, nil, false
			}
		}
	}
}

// pace returns how long to wait before the next scan, which is wait unless
// scanning is costly.
func pace(wait, fastest time.Duration) time.Duration {
	return max(wait, min(scanShare*fastest, maxPace))
}

// interrupts reports whether a change of the file name makes a running pass
// outdated.
func interrupts(name string) bool {
	if slices.Contains(strings.Split(name, "/"), "testdata") {
		return false
	}

	return strings.HasSuffix(name, ".go") || isModuleFile(path.Base(name))
}

// absorbEchoes returns base without the changes that tests make again in every
// pass. It counts in echo, for each file that does not interrupt, the passes in
// a row during which it changed.
func absorbEchoes(base, now State, echo map[string]int) State {
	changed := base.Diff(now)

	maps.DeleteFunc(echo, func(name string, _ int) bool { return !slices.Contains(changed, name) })

	out := maps.Clone(base)

	for _, name := range changed {
		if interrupts(name) {
			continue
		}

		echo[name]++
		if echo[name] < echoLimit {
			continue
		}

		delete(echo, name)

		if sum, ok := now[name]; ok {
			out[name] = sum
		} else {
			delete(out, name)
		}
	}

	return out
}

// merged returns a with the files of b.
func merged(a, b State) State {
	out := maps.Clone(a)
	maps.Copy(out, b)

	return out
}
