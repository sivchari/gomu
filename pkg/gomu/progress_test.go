package gomu

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sivchari/gomu/internal/mutation"
)

// fakeClock is the time of a progress under test.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func testProgress(w io.Writer, live bool) (*progress, *fakeClock) {
	clock := &fakeClock{t: time.Unix(1000, 0)}

	return newProgress(w, live, clock.now), clock
}

func TestProgress_PlainWritesLinesAtIntervals(t *testing.T) {
	var b strings.Builder

	p, clock := testProgress(&b, false)

	p.testing(100, 10, 2)

	for range 29 {
		clock.advance(time.Second)
		p.tick()
	}

	p.decided(mutation.StatusSurvived)
	clock.advance(time.Second)
	p.tick()
	p.close()

	want := "gomu: testing 100 mutants (10 reused from earlier runs)\n" +
		"gomu: testing 11/100 (11%), 3 survivors, 30s\n"
	if b.String() != want {
		t.Errorf("output = %q, want %q", b.String(), want)
	}
}

func TestProgress_LiveRewritesOneLine(t *testing.T) {
	var b strings.Builder

	p, clock := testProgress(&b, true)

	p.testing(100, 0, 0)

	for range 40 {
		clock.advance(time.Second)
		p.decided(mutation.StatusKilled)
	}

	p.tick()
	p.close()

	out := b.String()
	if strings.Contains(out, "\n") || strings.Contains(out, "\x1b") {
		t.Errorf("a live line has newlines or escape codes: %q", out)
	}

	if want := "\rgomu: testing 40/100 (40%), 0 survivors, 40s, about 1m left"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q: %q", want, out)
	}

	// Closing leaves the line blank and the cursor at its start.
	parts := strings.Split(out, "\r")
	if last, blank := parts[len(parts)-1], parts[len(parts)-2]; last != "" || strings.TrimSpace(blank) != "" {
		t.Errorf("the line is not cleared: %q", out)
	}
}

func TestProgress_EstimateWaitsForEnoughVerdicts(t *testing.T) {
	var b strings.Builder

	p, clock := testProgress(&b, true)

	p.testing(1000, 0, 0)

	for range 500 {
		p.decided(mutation.StatusNotViable)
	}

	clock.advance(time.Minute)
	p.decided(mutation.StatusKilled)
	p.tick()
	p.close()

	if strings.Contains(b.String(), "left") {
		t.Errorf("an estimate from one test run: %q", b.String())
	}
}

func TestProgress_NoEstimateEarlyInTheRun(t *testing.T) {
	var b strings.Builder

	p, clock := testProgress(&b, true)

	// The reused verdicts say nothing about how far the run is.
	p.testing(1000, 500, 0)

	for range 100 {
		clock.advance(time.Second)
		p.decided(mutation.StatusKilled)
	}

	p.tick()
	p.close()

	if strings.Contains(b.String(), "left") {
		t.Errorf("an estimate with a fifth of the run decided: %q", b.String())
	}
}

func TestIsTerminal(t *testing.T) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}

	defer null.Close()

	file, err := os.Create(t.TempDir() + "/out")
	if err != nil {
		t.Fatal(err)
	}

	defer file.Close()

	for name, w := range map[string]io.Writer{"buffer": &strings.Builder{}, "file": file, "null device": null} {
		if isTerminal(w) {
			t.Errorf("%s is taken for a terminal", name)
		}
	}
}
