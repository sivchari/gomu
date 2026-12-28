package stmtsinit

import (
	"regexp"
	"runtime/debug"
	"testing"
)

func TestChain(t *testing.T) {
	for n, want := range [][2]int{{1, 0}, {4, 0}, {20, 1}, {30, 1}} {
		if got, calls := Chain(n); got != want[0] || calls != want[1] {
			t.Errorf("Chain(%d) = %d, %d, want %v", n, got, calls, want)
		}
	}
}

func TestCount(t *testing.T) {
	if sum, i := Count(5); sum != 3 || i != 5 {
		t.Errorf("Count(5) = %d, %d", sum, i)
	}
}

func TestPick(t *testing.T) {
	for n, want := range []int{10, 11, 112} {
		if got := Pick(n); got != want {
			t.Errorf("Pick(%d) = %d, want %d", n, got, want)
		}
	}
}

// TestAt checks the line the panic of an index out of range comes from.
func TestAt(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}

		if !regexp.MustCompile(`stmtsinit[.]go:77\b`).Match(debug.Stack()) {
			t.Errorf("the panic is not where At is:\n%s", debug.Stack())
		}
	}()

	if At([]int{3}, 0) != 3 {
		t.Error("At")
	}

	At(nil, 0)
}

func TestSent(t *testing.T) { Sent() }
