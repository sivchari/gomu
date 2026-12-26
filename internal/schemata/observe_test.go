package schemata

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/analysis"
)

const observeSrc = `package m

import "errors"

type T struct {
	ok bool
	n  int
}

type Flag bool

var calls int

func truth(b bool) bool {
	calls++
	println("truth", calls)

	return b
}

func num(n int) int {
	calls++
	println("num", calls)

	return n
}

func Less(a, b int) bool { return a < b }

func Guard(p *T) bool { return p != nil && p.ok }

func Deref(p *T) bool { return p == nil || p.n > 0 }

func Index(s []int, i int) bool { return i < len(s) && s[i] > 0 }

func Div(a, b int) int { return a / b }

func Times(a, b int) int { return a * b }

func Times2(a, b float64) float64 { return a * b }

func Move(x int, n uint) int { return x << n }

func Mask(a, b int) int { return a & b }

func Flip(x float64) float64 { return -x }

func FlipInt(x int) int { return -x }

func Below(a, b float64) bool { return a < b }

func ImpureLeft(a, b bool) bool { return truth(a) || b }

func ImpureRight(a, b bool) bool { return a || truth(b) }

func ImpureBoth(a, b bool) bool { return truth(a) && truth(b) }

func ImpureSwap(a, b bool) bool { return truth(a) && b }

func ImpureCmp(a, b int) bool { return num(a) < b }

func Named(a, b int) Flag { return a < b }

func Lit(s string) bool { return s == "x" }

func Cond(n int) int {
	if n > 10 {
		return 1
	}

	return 0
}

func Multi(a, b, c int) bool {
	return a < b && // first
		b < c
}

func Pass(err error) error {
	return err
}

var Sentinel = errors.New("sentinel")

// Pair has a mutant in each result, so the second is not the first of its site.
func Pair(err error) (error, error) {
	return err, err
}

func Child(a, b int) bool { return a >= b }

func Spawn(a, b int) bool {
	ch := make(chan bool)
	go func() { ch <- a != b }()

	return <-ch
}

func Late(a, b int) bool { return a <= b }

func Often(a, b int) bool { return a == b }

// Unwind evaluates a comparison while a panic unwinds it.
func Unwind(p *T) (msg string) {
	defer func() { msg, _ = recover().(string) }()

	func() {
		defer func() {
			if p == nil || p.n > 0 {
				msg = "seen"
			}
		}()

		panic("boom")
	}()

	return "no panic"
}

func Init(a, b int) bool { return a > b }

var AtInit = Init(1, 1)

func Main(a, b int) bool { return a != b }
`

const observeTest = `package m

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"testing"
)

func TestMain(m *testing.M) {
	Main(1, 1)
	os.Exit(m.Run())
}

func caught(f func()) {
	defer func() { fmt.Println("caught", recover()) }()

	f()
}

func TestPlain(t *testing.T) {
	fmt.Println(Less(1, 2), Less(3, 2))
	fmt.Println(Guard(&T{ok: true}), Guard(&T{}))
	fmt.Println(Deref(&T{n: 1}))
	fmt.Println(Index([]int{1}, 0))
	fmt.Println(Div(6, 3))
	fmt.Println(Times(2, 2), Times2(2, 2))
	fmt.Println(Move(0, 1), Mask(3, 3))
	fmt.Println(Flip(1), FlipInt(0))
	fmt.Println(Below(1, 2), Below(3, 2))
	fmt.Println(ImpureLeft(true, true), ImpureRight(false, true))
	fmt.Println(ImpureSwap(true, false), ImpureSwap(false, false))
	fmt.Println(ImpureCmp(1, 2), ImpureCmp(3, 2))
	fmt.Println(Named(1, 2), Lit("y"), Cond(1), Multi(1, 2, 3))
	fmt.Println(Pass(nil), Child(3, 2), Unwind(&T{n: 1}))
	fmt.Println(Pair(Sentinel))
}

func TestEqual(t *testing.T) {
	fmt.Println(Less(2, 2))
	fmt.Println(Below(2, 2))
}

func TestZero(t *testing.T) {
	fmt.Println(Flip(0), FlipInt(0), Times2(0, math.Copysign(0, -1)), Times(0, 0))
}

func TestNaN(t *testing.T) {
	fmt.Println(Below(math.NaN(), 1))
}

func TestPanics(t *testing.T) {
	caught(func() { fmt.Println(Guard(nil)) })
	caught(func() { fmt.Println(Deref(nil)) })
	caught(func() { fmt.Println(Index(nil, 0)) })
	caught(func() { fmt.Println(Div(1, 0)) })
}

func TestImpure(t *testing.T) {
	fmt.Println(ImpureLeft(false, true))
	fmt.Println(ImpureRight(true, false))
	fmt.Println(ImpureBoth(true, true))
}

func TestParallelSame(t *testing.T) {
	t.Parallel()
	fmt.Println(Mask(7, 7))
}

func TestParallelDiffers(t *testing.T) {
	t.Parallel()
	t.Run("sub", func(t *testing.T) {
		t.Parallel()
		fmt.Println(Mask(1, 2))
	})
}

func TestChild(t *testing.T) {
	if os.Getenv("OBSERVE_CHILD") != "" {
		fmt.Println(Child(2, 2))

		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestChild$", "-test.v")
	cmd.Env = append(os.Environ(), "OBSERVE_CHILD=1")

	out, err := cmd.CombinedOutput()
	fmt.Println(string(out[:0]), err)
}

func TestGoroutine(t *testing.T) { fmt.Println(Spawn(2, 2)) }

var (
	gate = make(chan struct{})
	late = make(chan bool)
)

func TestLeaves(t *testing.T) {
	go func() {
		<-gate
		late <- Late(2, 2)
	}()
}

func TestWaits(t *testing.T) {
	close(gate)
	fmt.Println(<-late)
}

func TestOften(t *testing.T) {
	n := 0

	for i := range 10000 {
		if Often(i, i) {
			n++
		}
	}

	fmt.Println(n)
}
`

// observeTests are the tests of observeTest, those that need each other as one.
var observeTests = []string{
	"TestPlain", "TestEqual", "TestZero", "TestNaN", "TestPanics", "TestImpure",
	"TestParallelSame", "TestParallelDiffers", "TestChild", "TestGoroutine",
	"TestLeaves|TestWaits", "TestOften",
}

// seenBy returns the tests in whose own run the record says the mutant id
// differs.
func seenBy(records map[string]*Record, id int) []string {
	var out []string

	for _, name := range observeTests {
		if records[name].Differ[id] {
			out = append(out, name)
		}
	}

	return out
}

// outputOf runs the tests named, in one process, with mutant id on, and returns
// what they printed, in no order, and whether they passed.
func outputOf(t *testing.T, plan *Plan, bin, dir string, id int, tests []string) (string, bool) {
	t.Helper()

	cmd := exec.Command(bin, "-test.run=^("+strings.Join(tests, "|")+")$", "-test.count=1",
		"-test.shuffle=off", "-test.timeout="+fixtureTimeLimit)
	cmd.Dir = dir

	cmd.Env = append(os.Environ(), EnvVar+"="+plan.ActiveValue(id))

	out, err := cmd.CombinedOutput()

	lines := slices.DeleteFunc(strings.Split(string(out), "\n"), func(line string) bool {
		return strings.HasPrefix(line, "ok") || strings.HasPrefix(line, "PASS")
	})
	slices.Sort(lines)

	return strings.Join(lines, "\n"), err == nil
}

// recordValues builds the fixture with the mutants load gives, records a run of
// each of its tests, and runs each compared mutant against the tests in whose
// run it never differs: their output must be the original's.
func recordValues(t *testing.T, load func(*testing.T, map[string]string) (*analysis.TypedPackage, string, []Input)) ([]Input, *Plan, map[string]*Record) {
	t.Helper()

	pkg, dir, inputs := load(t, map[string]string{"a.go": observeSrc, "a_test.go": observeTest})

	plan, err := Build(pkg, inputs)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	install(t, plan)

	bin := compileTests(t, dir)

	records := make(map[string]*Record, len(observeTests))

	for _, name := range observeTests {
		records[name], err = recordRun(t, plan, bin, dir, "^("+name+")$")
		if err != nil {
			t.Fatal(err)
		}
	}

	checked := 0

	for _, in := range inputs {
		id, ok := plan.ID[in.Index]
		if !ok || !plan.Compared[id] {
			continue
		}

		seen := seenBy(records, id)
		unseen := slices.DeleteFunc(slices.Clone(observeTests), func(name string) bool {
			return slices.Contains(seen, name)
		})

		if len(unseen) == 0 {
			continue
		}

		checked++

		want, passed := outputOf(t, plan, bin, dir, 0, unseen)
		if got, ok := outputOf(t, plan, bin, dir, id, unseen); got != want || ok != passed {
			t.Errorf("line %d, %s with %s: %v saw no other value, but print\n%s\nwant\n%s",
				in.Mutant.Line, in.Mutant.Original, in.Mutant.Mutated, unseen, got, want)
		}
	}

	if checked < 20 {
		t.Errorf("checked %d mutants", checked)
	}

	return inputs, plan, records
}

// TestBuild_RecordsWhichMutantsSeeAnotherValue checks in which tests' runs a
// record says each value differs, whether it does so in the test, in a process
// it started, in a goroutine, in init or in TestMain.
func TestBuild_RecordsWhichMutantsSeeAnotherValue(t *testing.T) {
	t.Parallel()

	inputs, plan, records := recordValues(t, loadMinimalPackage)

	all := observeTests
	none := []string{}

	// The want of a mutant that is not compared is nil: it counts as different
	// wherever its site is passed.
	cases := []struct {
		at, original, mutated string
		want                  []string
	}{
		{"func Less", "<", "<=", []string{"TestEqual"}},
		{"func Guard", "&&", "left operand", []string{"TestPlain"}},
		{"func Guard", "!=", "true", []string{"TestPanics"}},
		{"func Deref", "||", "right operand", []string{"TestPanics"}},
		{"func Index", "<", "<=", []string{"TestPanics"}},
		{"func Div", "/", "*", []string{"TestPlain", "TestPanics"}},
		{"func Times(", "*", "+", none},
		{"func Times2", "*", "+", []string{"TestZero"}},
		{"func Move", "<<", ">>", none},
		{"func Mask", "&", "|", []string{"TestParallelDiffers"}},
		{"func Flip(", "-", "+", []string{"TestPlain", "TestZero"}},
		{"func FlipInt", "-", "+", none},
		{"func Below", "<", "<=", []string{"TestEqual"}},
		{"func ImpureLeft", "||", "left operand", []string{"TestImpure"}},
		{"func ImpureLeft", "||", "!=", []string{"TestPlain"}},
		{"func ImpureLeft", "||", "right operand", nil},
		{"func ImpureRight", "||", "left operand", []string{"TestPlain"}},
		{"func ImpureRight", "||", "!=", []string{"TestImpure"}},
		{"func ImpureRight", "||", "true", nil},
		{"func ImpureSwap", "&&", "left operand", []string{"TestPlain"}},
		{"func ImpureCmp", "<", "<=", none},
		{"func ImpureCmp", "<", "false", nil},
		{"return err, err", "err", "nil", []string{"TestPlain"}},
		{"return err", "err", "nil", none},
		{"func Child", ">=", ">", []string{"TestChild"}},
		{"ch <- a != b", "!=", "<", none},
		{"ch <- a != b", "!=", "true", []string{"TestGoroutine"}},
		{"func Late", "<=", "<", []string{"TestLeaves|TestWaits"}},
		{"func Often", "==", "<=", none},
		{"func Often", "==", "false", []string{"TestOften"}},
		{"if n > 10", ">", ">=", none},
		{"func Init", ">", ">=", all},
		{"func Main", "!=", "<", none},
		{"func Main", "!=", "true", all},
	}

	for _, c := range cases {
		id := idOf(t, plan, inputs, lineOf(t, observeSrc, c.at), c.original, c.mutated)

		if !plan.Compared[id] {
			if c.want != nil {
				t.Errorf("%s %s -> %s is not compared", c.at, c.original, c.mutated)
			}

			continue
		}

		if got := seenBy(records, id); c.want == nil || !slices.Equal(got, c.want) && len(got)+len(c.want) > 0 {
			t.Errorf("%s %s -> %s: differs in %v, want %v", c.at, c.original, c.mutated, got, c.want)
		}
	}
}

// TestBuild_RecordsTheValuesOfSwappedOperators checks the forms that only the
// whole set of mutants has, such as || in the place of &&.
func TestBuild_RecordsTheValuesOfSwappedOperators(t *testing.T) {
	t.Parallel()

	inputs, plan, records := recordValues(t, loadPackage)
	swapped := func(at string) int {
		return idOf(t, plan, inputs, lineOf(t, observeSrc, at), "&&", "||")
	}

	if id := swapped("func ImpureSwap"); !plan.Compared[id] || !slices.Equal(seenBy(records, id), []string{"TestPlain"}) {
		t.Errorf("|| for truth(a) && b: compared %v, seen by %v, want TestPlain", plan.Compared[id], seenBy(records, id))
	}

	// What the second operand does happens or not, whatever it yields.
	if plan.Compared[swapped("func ImpureBoth")] {
		t.Error("|| for truth(a) && truth(b) is compared")
	}
}

// TestBuild_WithoutValuesComparesNone checks the option for runs that another
// run need not repeat.
func TestBuild_WithoutValuesComparesNone(t *testing.T) {
	t.Parallel()

	pkg, _, inputs := loadPackage(t, map[string]string{"a.go": observeSrc, "a_test.go": observeTest})

	plan, err := Build(pkg, inputs, WithoutValues())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if len(plan.Compared) != 0 {
		t.Errorf("%d mutant(s) are compared", len(plan.Compared))
	}

	for path, content := range plan.Files {
		if strings.Contains(string(content), "Observe(") || strings.Contains(string(content), "Logic(") {
			t.Errorf("%s compares values:\n%s", path, content)
		}
	}
}
