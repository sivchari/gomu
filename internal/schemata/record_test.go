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

func TestBig(t *testing.T) { _ = Loop(10000) }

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
// reached from init or from a goroutine is global, and what a test that calls
// os.Exit did is kept.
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

	if !got.Test[add] || got.Count[add] != 1 {
		t.Errorf("TestAdd: Add's site: test %v, count %d; want a pass from the test", got.Test[add], got.Count[add])
	}

	if got.Passed(sub) || got.Passed(mul) || got.Passed(spawn) {
		t.Errorf("TestAdd passed sites it does not reach: %v", got.Count)
	}

	if !got.Global[initial] || got.Test[initial] {
		t.Errorf("the site of Init is passed before the test: global %v, test %v", got.Global[initial], got.Test[initial])
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSub$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Test[sub] || got.Passed(add) {
		t.Errorf("TestSub: %v", got.Count)
	}

	got, err = recordRun(t, plan, bin, dir, "^TestLoop$")
	if err != nil {
		t.Fatal(err)
	}

	if n := got.Count[incr]; n < 64 || n > 100 {
		t.Errorf("TestLoop passes the increment 100 times; the record says %d", n)
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSpawn$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Global[spawn] {
		t.Errorf("a goroutine started by the test is not the test: %v %v", got.Global, got.Test)
	}

	got, err = recordRun(t, plan, bin, dir, "^TestSubtests$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Test[mul] || got.Global[mul] {
		t.Errorf("a parallel subtest is a test: test %v, global %v", got.Test[mul], got.Global[mul])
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
	if err := os.WriteFile(file, []byte("7 N 1 1\n"), 0o600); err != nil {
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

	if err := os.WriteFile(file, []byte("7 S\n7 U 4 TestX\n7 N 4 8\n9 U 5 TestY\n7 N 4 1"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := ReadRecord(file)
	if err != nil {
		t.Fatal(err)
	}

	if !got.Units[4]["TestX"] || got.Count[4] != 8 || !got.Descendant[5] || got.Passed(6) {
		t.Errorf("ReadRecord = %+v", got)
	}
}

// TestBuild_StopsAMutantThatLoopsOnTheLimit runs the loop with its increment
// turned into a decrement: the process ends by itself with the exit status
// meant for it once the site has been passed limit times.
func TestBuild_StopsAMutantThatLoopsOnTheLimit(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": recordSrc, "a_test.go": recordTest})
	install(t, plan)

	bin := compileTests(t, dir)
	id := idOf(t, plan, inputs, lineOf(t, recordSrc, "\t\ti++"), "++", "--")

	run := func(value string) (string, int) {
		cmd := exec.Command(bin, "-test.run", "^TestLoop$", "-test.count=1")
		cmd.Dir = dir

		cmd.Env = append(os.Environ(), EnvVar+"="+value)

		out, _ := cmd.CombinedOutput()

		return string(out), cmd.ProcessState.ExitCode()
	}

	out, code := run(plan.ActiveLimited(id, 5000))
	if code != LoopExitCode || !strings.Contains(out, LoopMessage) {
		t.Errorf("exit %d, output %q; want exit %d with %q", code, out, LoopExitCode, LoopMessage)
	}

	// The limit is the site's, so a limit it stays under changes nothing.
	if out, code := run(plan.ActiveLimited(0, 1)); code != 0 {
		t.Errorf("no mutant on, limit 1: exit %d\n%s", code, out)
	}
}

// TestBuild_RecordsWhoPassesEachSiteInOneRun runs several tests in one process:
// each site is credited to the test whose stack it was passed on, sites passed
// from elsewhere are global, a site passed very often is hot, and a test whose
// name the stack does not give is ambiguous.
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

	got, err := recordRun(t, plan, bin, dir, "^(TestAdd|TestSub|TestSubtests|TestSpawn|TestBig)$")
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

	if !got.Global[spawn] {
		t.Errorf("a goroutine of a test is global: global %v units %v", got.Global[spawn], got.Units[spawn])
	}

	if !got.Hot[incr] || len(got.Ambiguous) != 0 {
		t.Errorf("10000 passes make the site hot: hot %v, ambiguous %v", got.Hot[incr], got.Ambiguous)
	}

	got, err = recordRun(t, plan, bin, dir, "^(TestAdd|TestHelper)$")
	if err != nil {
		t.Fatal(err)
	}

	if !got.Ambiguous[mul] {
		t.Errorf("a subtest written by a helper cannot be named: %v %v", got.Ambiguous, got.Units[mul])
	}
}

// TestBuild_RecordStopValueEndsAtTheFirstSiteOfAnUnknownTest runs all tests
// in recording mode only to learn whether they can be told apart: the run ends
// at the site TestHelper passes, before TestSpawn after it would run.
func TestBuild_RecordStopValueEndsAtTheFirstSiteOfAnUnknownTest(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": recordSrc, "a_test.go": recordTest})
	install(t, plan)

	bin := compileTests(t, dir)
	mul := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Mul"), "*")
	sub := keyAt(t, plan, inputs, lineOf(t, recordSrc, "func Sub"), "-")

	file := filepath.Join(t.TempDir(), "record")

	cmd := exec.Command(bin, "-test.run", "^(TestHelper|TestSub)$", "-test.count=1", "-test.shuffle=off")
	cmd.Dir = dir

	cmd.Env = append(os.Environ(), EnvRecord+"="+plan.RecordStopValue(file))

	_ = cmd.Run()

	// TestSub is declared first and runs first; TestHelper ends the run.
	if code := cmd.ProcessState.ExitCode(); code != RecordStopExitCode {
		t.Fatalf("exit status %d, want %d", code, RecordStopExitCode)
	}

	got, err := ReadRecord(file)
	if err != nil {
		t.Fatal(err)
	}

	if !got.Ambiguous[mul] || !got.Passed(sub) {
		t.Errorf("record: ambiguous %v, counts %v; want what was passed up to the stop", got.Ambiguous, got.Count)
	}
}
