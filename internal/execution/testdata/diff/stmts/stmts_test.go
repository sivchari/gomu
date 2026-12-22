package stmts

import (
	"fmt"
	"slices"
	"testing"
)

func logged(t *testing.T, want ...string) {
	t.Helper()

	if !slices.Equal(Log, want) {
		t.Errorf("Log = %v, want %v", Log, want)
	}

	Log = nil
}

func TestProc(t *testing.T) {
	Proc(1)
	logged(t, "proc", "1")
}

func TestLoops(t *testing.T) {
	if got := Loops([]int{1, 2}); got != 5 {
		t.Errorf("Loops = %d", got)
	}

	// The log of the loops is not looked at: the mutants that empty them
	// survive unless the sum changes.
	Log = nil
}

func TestBranches(t *testing.T) {
	Branches(true)
	logged(t, "then", "bare", "lit")

	Branches(false)
	logged(t, "else", "bare", "lit")
}

func TestStmts(t *testing.T) {
	ch := make(chan int, 1)

	if got := Stmts(ch); got != 12 || len(ch) != 1 {
		t.Errorf("Stmts = %d, %d queued", got, len(ch))
	}

	// "expr" and "deferred" are logged and not checked.
	Log = nil
}

func TestSw(t *testing.T) {
	for n, want := range map[int]int{1: 11, 2: 1, 3: 30, 4: -1} {
		if got := Sw(n); got != want {
			t.Errorf("Sw(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestKind(t *testing.T) {
	if got := Kind("a") + Kind(1); got != "stringint1" {
		t.Errorf("Kind = %s", got)
	}
}

func TestTerminating(t *testing.T) {
	if Term(1) != 1 || Term(0) != 2 || TermIf(1) != 1 || TermIf(0) != 2 || Pan(3) != 3 || Dead() != 1 {
		t.Error("terminating")
	}
}

func TestLits(t *testing.T) {
	s, n, b, c, f, l, name := Lits()
	if s != "x" || n != 5 || !b || c || f != 1.5 || l != 3 || name != "n" {
		t.Errorf("Lits = %v %v %v %v %v %v %v", s, n, b, c, f, l, name)
	}

	x, y := Iface()
	if fmt.Sprintf("%v %T %v %T", x, x, y, y) != "2.5 float64 3 int" {
		t.Errorf("Iface = %v %v", x, y)
	}
}

func TestLocal(t *testing.T) {
	// The second call is not looked at.
	if s, n, d, l := Local(1); s != "abc!" || n != 11 || d != 5e9 || l != 2 {
		t.Errorf("Local = %v %v %v %v", s, n, d, l)
	}
}

func TestConst(t *testing.T) {
	if Const(2) != 10 {
		t.Errorf("Const = %d", Const(2))
	}

	_ = T{A: 1}
}

func TestMulti(t *testing.T) {
	// Where is on line 199: the lines of the file must not move.
	if got := Multi(1, 2); got != 4+199 {
		t.Errorf("Multi = %d", got)
	}
}

func TestHead(t *testing.T) {
	Log = nil

	if Head(4) != 2 || Head(1) != 0 {
		t.Error("Head")
	}

	if want := []string{"probe", "probe", "probe", "probe"}; !slices.Equal(Log[:4], want) {
		t.Errorf("Log = %v", Log)
	}

	Log = nil
}

func TestNamed(t *testing.T) {
	if Named(1) != 3 || Named(2) != 0 {
		t.Error("Named")
	}
}
