package schemata

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const recordSrc = `package m

import "time"

// Init is computed before any test starts.
var Init = initial()

func initial() int {
	x := 4

	return x + 2
}

func Add(a, b int) int { return a + b }

func Sub(a, b int) int { return a - b }

func Mul(a, b int) int { return a * b }

func Loop(n int) int {
	s, i := 0, 0
	for i < n {
		i++
		s += i
	}

	return s
}

// Spawn computes in a goroutine that no test frame is on the stack of.
func Spawn() int {
	ch := make(chan int)
	k := 7
	go func() { ch <- k * 7 }()

	return <-ch
}

func Slow() { time.Sleep(time.Millisecond) }
`

const recordTest = `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) { _ = Add(1, 2) }

func TestSub(t *testing.T) { _ = Sub(3, 1) }

func TestLoop(t *testing.T) { _ = Loop(100) }

func TestSpawn(t *testing.T) { _ = Spawn() }

func TestSubtests(t *testing.T) {
	t.Run("a", func(t *testing.T) { t.Parallel(); _ = Mul(2, 3) })
}

func TestBig(t *testing.T) { _ = Loop(4095) }

func TestAtLimit(t *testing.T) { _ = Loop(1) }

func TestAfterLimit(t *testing.T) { _ = Loop(1) }

// runCase must stay out of line: once inlined into TestHelper, the subtest
// closure is named after TestHelper and the stack would say which test ran.
//
//go:noinline
func runCase(t *testing.T, f func()) {
	t.Run("case", func(t *testing.T) { f() })
}

func TestHelper(t *testing.T) { runCase(t, func() { _ = Mul(1, 1) }) }

func TestExit(t *testing.T) {
	_ = Sub(5, 4)
	os.Exit(3)
}
`

// recordRun runs the tests matching pattern of the compiled binary in
// recording mode and returns what they wrote down.
func recordRun(t *testing.T, plan *Plan, bin, dir, pattern string) (*Record, error) {
	t.Helper()

	file := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "-test.run", pattern, "-test.count=1")
	cmd.Dir = dir

	cmd.Env = append(os.Environ(), EnvRecord+"="+plan.RecordValue(file))

	_ = cmd.Run() // TestExit exits with 3

	return ReadRecord(file)
}

// keyAt returns the key of the first mutant at line whose original code is original.
func keyAt(t *testing.T, plan *Plan, inputs []Input, line int, original string) int {
	t.Helper()

	for _, in := range inputs {
		if in.Mutant.Line == line && in.Mutant.Original == original {
			key, ok := plan.Key[in.Index]
			if !ok {
				t.Fatalf("line %d %s is not switched: %s", line, original, plan.Fallback[in.Index])
			}

			return key
		}
	}

	t.Fatalf("no mutant at line %d with %q", line, original)

	return 0
}

// TestBuild_RecordsThePassesOfEachRun runs single tests of a rewritten package
// in recording mode: a site is passed by the test that reaches it only, a site
// reached from init or a goroutine is unattributed, and what a test that
// calls os.Exit did is kept.
func TestBuild_RecordsThePassesOfEachRun(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": recordSrc, "a_test.go": recordTest})
	install(t, plan)

	bin := compileTests(t, dir)

	add := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Add"), "+")
	sub := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Sub"), "-")
	mul := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Mul"), "*")
	initial := keyAt(t, plan, inputs, lineOf(t, recordSrc, "return x + 2"), "+")
	spawn := keyAt(t, plan, inputs, lineOf(t, recordSrc, "ch <- k"), "*")
	incr := keyAt(t, plan, inputs, lineOf(t, recordSrc, "\t\ti++"), "++")

	got, err := recordRun(t, plan, bin, dir, "^TestAdd$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(add) || !got.Units[add]["TestAdd"] {
		t.Error("TestAdd did not record Add's site and its test")
	}

	if got.Passed(sub) || got.Passed(mul) || got.Passed(spawn) {
		t.Error("TestAdd passed sites it does not reach")
	}

	if !got.Passed(initial) || len(got.Units[initial]) != 0 {
		t.Error("the site of Init is passed before the test and has no test unit")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSub$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[sub]["TestSub"] || got.Passed(add) {
		t.Error("TestSub passes Sub's site only")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestLoop$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(incr) || !got.Units[incr]["TestLoop"] {
		t.Error("TestLoop did not record the increment and its test")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSpawn$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(spawn) || len(got.Units[spawn]) != 0 {
		t.Error("a goroutine started by TestSpawn passes a site with no test unit")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSubtests$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[mul]["TestSubtests"] {
		t.Error("a parallel subtest passes Mul's site on behalf of TestSubtests")
	}

	got, err = recordRun(t, plan, bin, dir, "^TestExit$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(sub) {
		t.Error("what TestExit did before os.Exit is lost")
	}
}

// TestReadRecord_NeedsTheStartLine says a file the runtime did not write to is
// an error, not an empty record.
func TestReadRecord_NeedsTheStartLine(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(file, []byte("7 P 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := ReadRecord(file)
	if err == nil || !strings.Contains(err.Error(), "did not record") {
		t.Errorf("ReadRecord = %v, want an error saying the binary did not record", err)
	}
}

// TestReadRecord_ToleratesATornLine keeps what was written before a kill.
func TestReadRecord_ToleratesATornLine(t *testing.T) {
	t.Parallel()

	file := filepath.Join(t.TempDir(), "record")

	if err := os.WriteFile(file, []byte("7 S\n7 P 4\n7 U 4 TestX\n9 S\n9 P 5\n9 U 5 TestY\n7 U 6"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := ReadRecord(file)
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(4) || !got.Units[4]["TestX"] || !got.Passed(5) || len(got.Units[5]) != 0 || got.Passed(6) {
		t.Errorf("ReadRecord = %+v", got)
	}
}

// TestBuild_RecordsWhoPassesEachSiteInOneRun runs several tests in one process:
// each site is credited to the test whose stack it was passed on. Later hits
// at a busy site and hits whose stack does not identify a test have no unit.
func TestBuild_RecordsWhoPassesEachSiteInOneRun(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": recordSrc, "a_test.go": recordTest})
	install(t, plan)

	bin := compileTests(t, dir)

	add := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Add"), "+")
	sub := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Sub"), "-")
	mul := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Mul"), "*")
	spawn := keyAt(t, plan, inputs, lineOf(t, recordSrc, "ch <- k"), "*")
	incr := keyAt(t, plan, inputs, lineOf(t, recordSrc, "\t\ti++"), "++")

	got, err := recordRun(t, plan, bin, dir, "^(TestAdd|TestSub|TestSubtests|TestSpawn|TestBig|TestAtLimit|TestAfterLimit)$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[add]["TestAdd"] || len(got.Units[add]) != 1 {
		t.Errorf("Add is passed by TestAdd only: %v", got.Units[add])
	}

	if !got.Units[sub]["TestSub"] || len(got.Units[sub]) != 1 {
		t.Errorf("Sub is passed by TestSub only: %v", got.Units[sub])
	}

	if !got.Units[mul]["TestSubtests"] {
		t.Errorf("a parallel subtest belongs to its test: %v", got.Units[mul])
	}

	if !got.Passed(spawn) || len(got.Units[spawn]) != 0 {
		t.Errorf("a goroutine has no test unit: %v", got.Units[spawn])
	}

	if units := got.Units[incr]; !units["TestBig"] || !units["TestAtLimit"] || units["TestAfterLimit"] {
		t.Errorf("the first 4096 hits contribute test units: %v", units)
	}

	got, err = recordRun(t, plan, bin, dir, "^(TestAdd|TestHelper)$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Passed(mul) || len(got.Units[mul]) != 0 {
		t.Errorf("a subtest written by a helper has no test unit: %v", got.Units[mul])
	}
}
