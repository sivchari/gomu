package watch

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"
)

// patience bounds the waits for a loop that does not do what it should. It is
// generous because a busy machine may hold a loop up for long, and it costs
// nothing when the loop does its part.
const patience = 5 * time.Minute

// fakeSource is a Source that shows a scan what the test serves it, so that no
// write of the test races with a scan.
type fakeSource struct {
	files   State      // owned by the test
	hidden  State      // files that are seen only once added
	serve   chan State // one for each Scan
	stopped chan struct{}
}

func (s *fakeSource) Scan() State {
	select {
	case files := <-s.serve:
		return files
	case <-s.stopped:
		return State{}
	}
}

func (s *fakeSource) Add(paths []string) State {
	added := State{}

	for _, p := range paths {
		if sum, ok := s.hidden[p]; ok {
			// A save the test has made by now is what the file holds.
			if saved, ok := s.files[p]; ok {
				sum = saved
			}

			// From now on the file is one of those a scan sees.
			s.files[p], added[p] = sum, sum
			delete(s.hidden, p)
		}
	}

	return added
}

// call is one pass the loop started.
type call struct {
	ctx     context.Context
	changed []string
	release chan struct{}
}

// harness runs a Loop whose clock only moves when the test says so.
type harness struct {
	t        *testing.T
	source   *fakeSource
	clock    chan time.Time
	calls    chan *call
	inputs   []string
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func startLoop(t *testing.T, inputs ...string) *harness {
	t.Helper()

	h := &harness{
		t: t,
		source: &fakeSource{
			files:   State{"a.go": "1", "testdata/in.txt": "1"},
			hidden:  State{"page.tmpl": "1"},
			serve:   make(chan State),
			stopped: make(chan struct{}),
		},
		clock:  make(chan time.Time),
		calls:  make(chan *call, 100),
		inputs: inputs,
		done:   make(chan struct{}),
	}

	var ctx context.Context

	ctx, h.cancel = context.WithCancel(context.Background())

	loop := &Loop{
		Source: h.source,
		Pass: func(ctx context.Context, changed []string, add func([]string)) {
			// A test that has the call finds the inputs watched.
			add(h.inputs)

			c := &call{ctx: ctx, changed: changed, release: make(chan struct{})}
			h.calls <- c

			select {
			case <-c.release:
			case <-ctx.Done():
				// A cancelled pass that gets here late must not be held up.
				add(h.inputs)
			}
		},
		// Unbuffered and shared: a send succeeds only once the loop waits.
		After:  func(time.Duration) <-chan time.Time { return h.clock },
		Poll:   time.Second,
		Settle: time.Second,
	}

	go func() {
		defer close(h.done)

		loop.Run(ctx)
	}()

	t.Cleanup(h.stop)
	h.scanned()

	return h
}

// write changes a file, which the next scan sees.
func (h *harness) write(name, content string) {
	h.source.files[name] = content
}

// scanned serves the scan the loop asks for.
func (h *harness) scanned() {
	h.t.Helper()

	select {
	case h.source.serve <- maps.Clone(h.source.files):
	case <-time.After(patience):
		h.t.Fatal("the loop does not scan")
	}
}

// tick lets the time the loop waits for pass, and serves the scan that follows.
func (h *harness) tick() {
	h.t.Helper()

	select {
	case h.clock <- time.Time{}:
		h.scanned()
	case <-time.After(patience):
		h.t.Fatal("the loop does not wait for the clock")
	}
}

// next returns the pass the loop starts, ticking until it does.
func (h *harness) next() *call {
	h.t.Helper()

	// A pass runs on its own goroutine, so how many ticks it takes for one to
	// show up is not fixed.
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); {
		select {
		case c := <-h.calls:
			return c
		default:
		}

		select {
		case c := <-h.calls:
			return c
		case h.clock <- time.Time{}:
			h.scanned()
		case <-time.After(patience):
			h.t.Fatal("the loop is stuck")
		}
	}

	h.t.Fatal("no pass started")

	return nil
}

// cancelled waits until the loop has cancelled the pass c.
func (h *harness) cancelled(c *call) {
	h.t.Helper()

	select {
	case <-c.ctx.Done():
	case <-time.After(patience):
		h.t.Fatal("the pass was not cancelled")
	}
}

// finish lets the pass c, which was not cancelled, return.
func (h *harness) finish(c *call) {
	h.t.Helper()
	close(c.release)
	// The loop looks at what changed while the pass ran.
	h.scanned()
}

func (h *harness) stop() {
	h.stopOnce.Do(func() {
		h.cancel()
		close(h.source.stopped)
	})

	select {
	case <-h.done:
	case <-time.After(patience):
		h.t.Error("the loop did not stop")
	}
}

// noMorePasses stops the loop, which waits for the pass it runs, and checks
// that no pass was started that the test has not seen.
func (h *harness) noMorePasses() {
	h.t.Helper()

	h.tick()
	h.tick()
	h.tick()
	h.stop()

	if n := len(h.calls); n != 0 {
		h.t.Errorf("%d pass(es) more than expected, the first of %v", n, (<-h.calls).changed)
	}
}

func wantChanged(t *testing.T, c *call, want ...string) {
	t.Helper()

	if !slices.Equal(c.changed, want) {
		t.Errorf("changed = %v, want %v", c.changed, want)
	}
}

func TestPace_BoundsTheShareOfScanningNotTheDelay(t *testing.T) {
	const poll = 500 * time.Millisecond

	for _, tt := range []struct {
		name          string
		fastest, want time.Duration
	}{
		{name: "no scan yet", want: poll},
		{name: "small tree", fastest: time.Millisecond, want: poll},
		{name: "large tree", fastest: 30 * time.Millisecond, want: 1500 * time.Millisecond},
		{name: "very large tree", fastest: time.Second, want: maxPace},
	} {
		if got := pace(poll, tt.fastest); got != tt.want {
			t.Errorf("%s: pace(%v, %v) = %v, want %v", tt.name, poll, tt.fastest, got, tt.want)
		}
	}
}

func TestLoop_PassAtStartThenWaits(t *testing.T) {
	h := startLoop(t)

	first := h.next()
	wantChanged(t, first)
	h.finish(first)

	h.noMorePasses()
}

func TestLoop_BurstBecomesOnePass(t *testing.T) {
	h := startLoop(t)
	h.finish(h.next())

	h.write("a.go", "2")
	h.tick()
	h.write("a.go", "3")
	h.tick()
	h.write("b.go", "1")
	h.tick()

	second := h.next()
	wantChanged(t, second, "a.go", "b.go")
	h.finish(second)

	h.noMorePasses()
}

func TestLoop_SaveDuringPassRestarts(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	h.write("a.go", "2")
	h.tick()

	h.cancelled(first)

	second := h.next()
	wantChanged(t, second, "a.go")

	if second.ctx.Err() != nil {
		t.Error("the new pass starts cancelled")
	}

	h.finish(second)
	h.noMorePasses()
}

func TestLoop_RestartsAlthoughSaveWasUndone(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	h.write("a.go", "2")
	h.tick()
	h.write("a.go", "1")
	h.cancelled(first)

	// The pass was cancelled, so what it was to do is still to be done.
	h.finish(h.next())
	h.noMorePasses()
}

func TestLoop_FileMadeAndRemovedDuringPassIsNoSave(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	// Some tests write a Go file into the module and remove it again.
	h.write("tmp/main.go", "1")
	h.tick()
	h.tick()

	if first.ctx.Err() != nil {
		t.Fatal("a new file cancelled the pass")
	}

	delete(h.source.files, "tmp/main.go")
	h.finish(first)
	h.noMorePasses()
}

func TestLoop_NewFileWaitsForThePass(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	h.write("b.go", "1")
	h.tick()
	h.tick()

	if first.ctx.Err() != nil {
		t.Fatal("a new file cancelled the pass")
	}

	h.finish(first)

	second := h.next()
	wantChanged(t, second, "b.go")
	h.finish(second)
	h.noMorePasses()
}

func TestLoop_RemovalDuringPassRestarts(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	delete(h.source.files, "a.go")
	h.tick()
	h.cancelled(first)

	h.finish(h.next())
	h.noMorePasses()
}

func TestLoop_TestdataDoesNotCancel(t *testing.T) {
	h := startLoop(t)
	first := h.next()

	// Tests may write there while they run.
	h.write("testdata/in.txt", "2")
	h.tick()
	h.tick()

	if first.ctx.Err() != nil {
		t.Fatal("a change of testdata cancelled the pass")
	}

	h.finish(first)

	second := h.next()
	wantChanged(t, second, "testdata/in.txt")
	h.finish(second)
	h.noMorePasses()
}

func TestLoop_FileWrittenByEveryPassStopsTriggering(t *testing.T) {
	h := startLoop(t)

	for _, content := range []string{"2", "3", "4"} {
		c := h.next()
		h.write("testdata/in.txt", content)
		h.finish(c)
	}

	h.noMorePasses()
}

func TestLoop_NewInputIsNotAChange(t *testing.T) {
	h := startLoop(t, "page.tmpl")
	h.finish(h.next())
	h.tick()
	h.tick()

	h.write("page.tmpl", "2")

	second := h.next()
	wantChanged(t, second, "page.tmpl")
	h.finish(second)
	h.noMorePasses()
}

func TestLoop_EndsWithContextAfterThePass(t *testing.T) {
	h := startLoop(t)
	c := h.next()

	h.stop()

	if c.ctx.Err() == nil {
		t.Error("the running pass was not cancelled")
	}

	select {
	case <-h.done:
	default:
		t.Error("Run did not return")
	}
}

// A save that lands after the pass has read an input, and before it ends, is
// one the next pass is for.
func TestLoop_InputSavedAfterThePassReadItStartsAPass(t *testing.T) {
	h := startLoop(t, "page.tmpl")
	first := h.next()

	h.write("page.tmpl", "2")
	h.finish(first)

	second := h.next()
	wantChanged(t, second, "page.tmpl")
	h.finish(second)
	h.noMorePasses()
}

func TestLoop_InputOfALaterPassSavedAfterItReadItStartsAPass(t *testing.T) {
	h := startLoop(t)
	h.finish(h.next())

	h.inputs = []string{"page.tmpl"}
	h.write("a.go", "2")
	h.tick()

	second := h.next()
	h.write("page.tmpl", "2")
	h.finish(second)

	third := h.next()
	wantChanged(t, third, "page.tmpl")
	h.finish(third)
	h.noMorePasses()
}

func TestLoop_InputOfACancelledPassSavedDuringItIsAChange(t *testing.T) {
	h := startLoop(t, "page.tmpl")
	first := h.next()

	h.write("page.tmpl", "2")
	h.write("a.go", "2")
	h.tick()
	h.cancelled(first)

	second := h.next()
	wantChanged(t, second, "a.go", "page.tmpl")
	h.finish(second)
	h.noMorePasses()
}
