package verdicts

import "github.com/sivchari/gomu/internal/mutation"

// SelectionSrc has a site for each way a test can come to run code: through
// init and TestMain (every test runs it), through a goroutine, a parallel
// subtest, an example and a fuzz seed, through state an earlier test left, and
// through none at all.
const SelectionSrc = `package m

var cfg = initCfg()

func initCfg() int {
	k := 4

	return k + 1
}

var booted int

func setup() {
	n := 2
	booted = n + 3
}

var state int

func Set(v int) { state = v * 2 }

func Get() int { return state / 2 }

func Par(a int) int { return a * 3 }

func Async() int {
	ch := make(chan int)
	k := 5

	go func() { ch <- k + 1 }()

	return <-ch
}

func Hello() string { return "hi" }

func Double(x int) int { return x + x }

func Never(a int) int { return a + 100 }

func Spin(n int) int {
	i := 0
	for i < n {
		i++
	}

	return i
}
`

// SelectionTest tests SelectionSrc.
const SelectionTest = `package m

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	setup()
	os.Exit(m.Run())
}

func TestBoot(t *testing.T) {
	if booted != 5 || cfg != 5 {
		t.Fatalf("booted %d, cfg %d", booted, cfg)
	}
}

func TestSet(t *testing.T) { Set(3) }

// TestGet passes alone, where state is 0, and with TestSet before it, where
// state is 6, so it can only tell the mutant of Get from the original after
// TestSet has run.
func TestGet(t *testing.T) {
	if Get()*2 != state {
		t.Fatalf("Get() = %d, state %d", Get(), state)
	}
}

func TestPar(t *testing.T) {
	t.Run("a", func(t *testing.T) {
		t.Parallel()

		if Par(2) != 6 {
			t.Fatal("Par")
		}
	})
}

func TestAsync(t *testing.T) {
	if Async() != 6 {
		t.Fatal("Async")
	}
}

func ExampleHello() {
	fmt.Println(Hello())
	// Output: hi
}

func TestHello(t *testing.T) {
	if Hello() != "hi" {
		t.Fatal("Hello")
	}
}

func FuzzDouble(f *testing.F) {
	f.Add(2)
	f.Fuzz(func(t *testing.T, x int) {
		if Double(x) != 2*x {
			t.Fatal("Double")
		}
	})
}

func TestSpin(t *testing.T) {
	if Spin(10) != 10 {
		t.Fatal("Spin")
	}
}
`

// AddSrc is the smallest package with mutants to kill.
const AddSrc = `package m

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }
`

// AddTest tests AddSrc; TestAlwaysFails fails unless -short skips it.
const AddTest = `package m

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("Add")
	}
}

func TestSub(t *testing.T) {
	if Sub(3, 1) != 2 {
		t.Fatal("Sub")
	}
}

func TestAlwaysFails(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}

	t.Fatal("always")
}
`

// ProjectFiles is a package shaped like a real project's: a module whose go
// directive predates generics, a build constraint in the old and the new form,
// a file the run does not mutate, and two test files, one of them external.
var ProjectFiles = map[string]string{
	"go.mod": "module example.com/old\n\ngo 1.12\n",
	"calc.go": `//go:build !ignore_me
// +build !ignore_me

// Package old is a library that has not moved its go directive since 2019.
package old

import "errors"

// Sum adds up the values.
func Sum(values ...int) int {
	total := 0

	for i := 0; i < len(values); i++ {
		total += values[i]
	}

	return total
}

// Div divides a by b.
func Div(a, b int) (int, error) {
	if b == 0 {
		return 0, errors.New("division by zero")
	}

	return a / b, nil
}
`,
	"other.go": `package old

// Name is in the package but is not what the run mutates.
func Name() string { return "old" }
`,
	"calc_test.go": `package old

import "testing"

func TestSum(t *testing.T) {
	if got := Sum(1, 2, 3); got != 6 {
		t.Fatalf("Sum = %d, want 6", got)
	}
}
`,
	"div_test.go": `package old

import "testing"

func TestDiv(t *testing.T) {
	if got, err := Div(6, 3); err != nil || got != 2 {
		t.Fatalf("Div = %d, %v", got, err)
	}

	if _, err := Div(1, 0); err == nil {
		t.Fatal("Div by zero must fail")
	}
}
`,
	"ext_test.go": `package old_test

import (
	"testing"

	"example.com/old"
)

func TestName(t *testing.T) {
	if old.Name() != "old" {
		t.Fatal("wrong name")
	}
}
`,
}

// FlagRun is flags after -- that select tests, and what they must lead to.
type FlagRun struct {
	Name string
	// Verdicts names the file of the overlay engine's verdicts.
	Verdicts string
	Args     []string
	// Want is the status of every mutant of Add.
	Want mutation.Status
}

// FlagRuns are flags after -- that select tests, each with the verdicts it
// must lead to.
var FlagRuns = []FlagRun{
	{
		Name:     "-run selects the tests",
		Verdicts: "testflags_run",
		Args:     []string{"-run", "^TestAdd$"},
		Want:     mutation.StatusKilled,
	},
	{
		Name:     "-short skips the failing test",
		Verdicts: "testflags_short",
		Args:     []string{"-short", "-count=1"},
		Want:     mutation.StatusKilled,
	},
	{
		Name:     "no test runs, so nothing was tested",
		Verdicts: "testflags_none",
		Args:     []string{"-run", "^TestNothing$"},
		Want:     mutation.StatusError,
	},
}
