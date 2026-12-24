package schemata

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

// stmtTypes are the mutant types that remove code or replace a literal.
var stmtTypes = map[string]bool{
	typeEmptyBlock: true, typeStmtRemoval: true, typeExprRemoval: true,
	typeAssignRemoval: true, typeSwitchBody: true, typeStringLit: true,
	typeBoundary: true, typeReturnZero: true, typeReturnBool: true,
}

const stmtSrc = `package m

import (
	"fmt"
	"runtime"
	"time"
)

type Level int

type Name string

var Log []string

func note(s string) { Log = append(Log, s) }

func send(c chan int) { c <- 7 }

func Proc(n int) {
	note("proc")
	note(fmt.Sprint(n))
}

func Loops(xs []int) int {
	sum := 0
	for _, x := range xs {
		sum += x
		note("range")
	}

	for i := 0; i < 2; i++ {
		note("for")
		sum++
	}

	return sum
}

func Branches(c bool) {
	if c {
		note("then")
	} else {
		note("else")
	}

	{
		note("bare")
	}

	func() {
		note("lit")
	}()
}

func Stmts(ch chan int) int {
	n := 1
	n++
	n += 2
	n = n * 3
	note("expr")
	defer note("deferred")

	done := make(chan int, 1)
	go send(done)

	select {
	case v := <-done:
		n += v
	case <-time.After(20 * time.Millisecond):
		note("timeout")
	}

	ch <- n

	return n
}

func Sw(n int) (r int) {
	switch n {
	case 1:
		r = 10

		fallthrough
	case 2:
		r += 1
	case 3:
		r = 30
	default:
		r = -1
	}

	return r
}

func Kind(v any) string {
	s := "none"

	switch x := v.(type) {
	case int:
		s = fmt.Sprint("int", x)
	case string:
		s = "string"
	}

	return s
}

func Term(n int) int {
	switch {
	case n > 0:
		return 1
	default:
		return 2
	}
}

func TermIf(n int) int {
	if n > 0 {
		return 1
	} else {
		return 2
	}
}

func Pan(n int) int {
	if n > 0 {
		return n
	}

	panic("negative")
}

func Dead() int {
	return 1
	panic("dead")
}

func Lits() (string, int, bool, bool, float64, Level, Name) {
	return "x", 5, true, false, 1.5, 3, "n"
}

func Iface() (any, any) {
	return 2.5, 3
}

func Local(i int) (string, int, time.Duration, Level) {
	s := "abc"
	n := 10
	d := 5 * time.Second
	l := Level(2)

	var f float64 = 2

	g := f * 3

	_ = g

	if i > 2 {
		n = 1_000
	}

	return s + "!", n + 1, d, l
}

const K = 3

var arr [4]int

type T struct {
	A int ` + "`json:\"a\"`" + `
}

func Const(i int) int {
	switch i {
	case 1:
		return 5
	}

	m := map[int]string{4: "four"}
	a := [...]string{2: "two"}

	return arr[2] + K + len(m[4]) + len(a[2])
}

func Where() int {
	_, _, line, _ := runtime.Caller(0)

	return line
}

func Multi(a, b int) int {
	n := a +
		b

	n++
	note("multi")

	return n + Where()
}
`

const stmtTest = `package m

import (
	"fmt"
	"testing"
)

func out(name string, v ...any) {
	fmt.Println("R:", name, v, Log)

	Log = nil
}

func TestAll(t *testing.T) {
	Proc(1)
	out("Proc")

	out("Loops", Loops([]int{1, 2}))

	Branches(true)
	Branches(false)
	out("Branches")

	ch := make(chan int, 1)
	out("Stmts", Stmts(ch), len(ch))

	for _, n := range []int{1, 2, 3, 4} {
		out("Sw", n, Sw(n))
	}

	out("Kind", Kind(1), Kind("a"), Kind(2.5))
	out("Term", Term(1), Term(0))
	out("TermIf", TermIf(1), TermIf(0))
	out("Pan", Pan(3))
	out("Dead", Dead())

	s, n, b, c, f, l, nm := Lits()
	out("Lits", s, n, b, c, f, l, nm)

	x, y := Iface()
	out("Iface", x, y, fmt.Sprintf("%T %T", x, y))

	out("Local", fmt.Sprint(Local(1)), fmt.Sprint(Local(3)))
	out("Const", Const(1), Const(2))
	out("Multi", Multi(1, 2))
	out("T", T{A: 1})
}
`

// result is what a run of the tests shows.
type result struct {
	lines string
	ok    bool
}

// summarize keeps the lines of the output the test prints on purpose.
func summarize(out string, ok bool) result {
	var lines []string

	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "R: ") || strings.HasPrefix(line, "panic:") {
			lines = append(lines, line)
		}
	}

	return result{lines: strings.Join(lines, "\n"), ok: ok}
}

// runOverlayWay builds the module in dir with in applied by itself, the way the
// overlay engine does, and runs its tests. built is false when the mutant does
// not compile.
func runOverlayWay(t *testing.T, dir, src string, in Input) (res result, built bool) {
	t.Helper()

	mutated, err := mutation.ApplyMutantToSourceKeepingLines([]byte(src), in.Path, in.Mutant)
	if err != nil {
		t.Errorf("apply %s: %v", in.Mutant.Description, err)

		return result{}, false
	}

	work := t.TempDir()

	for _, name := range []string{"go.mod", "a_test.go"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)

			return result{}, false
		}

		if err := os.WriteFile(filepath.Join(work, name), data, 0o600); err != nil {
			t.Error(err)

			return result{}, false
		}
	}

	if err := os.WriteFile(filepath.Join(work, filepath.Base(in.Path)), mutated, 0o600); err != nil {
		t.Error(err)

		return result{}, false
	}

	// An emptied select blocks for good: the timeout ends the run, with the same
	// message however it is built.
	cmd := exec.Command("go", "test", "-count=1", "-vet=off", "-v", "-timeout="+fixtureTimeLimit, ".")
	cmd.Dir = work

	out, err := cmd.CombinedOutput()
	if bytes.Contains(out, []byte("[build failed]")) || bytes.Contains(out, []byte("[setup failed]")) {
		return result{}, false
	}

	return summarize(string(out), err == nil), true
}

// ownBuildResult is what compareWithOwnBuilds found out about a fixture.
type ownBuildResult struct {
	plan   *Plan
	inputs []Input
	// switched counts the compared mutants by type and reasons lists why the
	// others of the same types are built on their own.
	switched map[string]int
	reasons  map[string][]string
	// compared is the number of mutants that also compile on their own.
	compared int
	// original is what the tests print with no mutant switched on.
	original string
}

// compareWithOwnBuilds rewrites the module of src and test, and runs every
// switched mutant of a.go that include accepts twice, switched on in the one
// build and built by itself, comparing what the tests print.
func compareWithOwnBuilds(t *testing.T, src, test string, include func(Input) bool) ownBuildResult {
	t.Helper()

	return compareWithOwnBuildsIn(t, testGoMod, src, test, include)
}

// compareWithOwnBuildsIn is compareWithOwnBuilds for the module with go.mod.
func compareWithOwnBuildsIn(t *testing.T, goMod, src, test string, include func(Input) bool) ownBuildResult {
	t.Helper()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": src, "a_test.go": test, "go.mod": goMod})

	return comparePlan(t, src, dir, inputs, plan, include)
}

// comparePlan is compareWithOwnBuilds for a plan that is already built of the
// package at dir, whose a.go holds src.
func comparePlan(t *testing.T, src, dir string, inputs []Input, plan *Plan, include func(Input) bool) ownBuildResult {
	t.Helper()

	install(t, plan)

	bin := compileTests(t, dir)

	original, ok := runActive(t, plan, bin, dir, 0)
	if !ok {
		t.Fatalf("the original fails:\n%s", original)
	}

	type job struct {
		in Input
		id int
	}

	res := ownBuildResult{
		plan: plan, inputs: inputs, switched: map[string]int{}, reasons: map[string][]string{},
		original: summarize(original, true).lines,
	}

	jobs := make([]job, 0, len(inputs))

	for _, in := range inputs {
		if !include(in) || filepath.Base(in.Path) != "a.go" {
			continue
		}

		id, ok := plan.ID[in.Index]
		if !ok {
			res.reasons[in.Mutant.Type] = append(res.reasons[in.Mutant.Type], plan.Fallback[in.Index])

			continue
		}

		res.switched[in.Mutant.Type]++

		jobs = append(jobs, job{in, id})
	}

	var (
		wg       sync.WaitGroup
		compared atomic.Int32
	)

	for _, j := range jobs {
		buildSlots <- struct{}{}

		wg.Go(func() {
			defer func() { <-buildSlots }()

			theirs, built := runOverlayWay(t, dir, src, j.in)
			if !built {
				// Not a mutant the executor would run: it is NOT_VIABLE
				// before any engine is asked.
				return
			}

			compared.Add(1)

			mine, mineOK := runActive(t, plan, bin, dir, j.id)

			got := summarize(mine, mineOK)
			if got.lines != theirs.lines || got.ok != theirs.ok {
				t.Errorf("%s (%s at line %d, %s -> %s) differs:\nswitched:\n%s\nok=%v\nbuilt alone:\n%s\nok=%v",
					j.in.Mutant.Description, j.in.Mutant.Type, j.in.Mutant.Line, j.in.Mutant.Original, j.in.Mutant.Mutated,
					got.lines, got.ok, theirs.lines, theirs.ok)
			}
		})
	}

	wg.Wait()

	res.compared = int(compared.Load())

	t.Logf("%d switched mutants, %d of them compile on their own and were compared", len(jobs), res.compared)

	if res.compared < len(jobs)/2 {
		t.Errorf("only %d of %d mutants compile on their own: the fixture compares too little", res.compared, len(jobs))
	}

	if testing.Verbose() {
		types := make([]string, 0, len(res.reasons))
		for typ := range res.reasons {
			types = append(types, typ)
		}

		sort.Strings(types)

		for _, typ := range types {
			slices.Sort(res.reasons[typ])
			t.Logf("%s: %d switched, left out: %v", typ, res.switched[typ], slices.Compact(res.reasons[typ]))
		}
	}

	return res
}

// TestBuild_StatementAndLiteralMutantsActLikeTheirOwnBuilds runs every mutant
// that removes code or replaces a literal twice, switched on in the one build
// and built by itself, and compares what the tests print.
func TestBuild_StatementAndLiteralMutantsActLikeTheirOwnBuilds(t *testing.T) {
	t.Parallel()

	res := compareWithOwnBuilds(t, stmtSrc, stmtTest, func(in Input) bool { return stmtTypes[in.Mutant.Type] })

	for typ := range stmtTypes {
		if res.switched[typ] == 0 {
			t.Errorf("no %s mutant was switched; fallbacks: %v", typ, res.reasons[typ])
		}
	}
}

// TestBuild_KeepsLinesWhereStatementsAreRemoved checks that the line of every
// statement and block end is where it was.
func TestBuild_KeepsLinesWhereStatementsAreRemoved(t *testing.T) {
	t.Parallel()

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": stmtSrc})

	path := filepath.Join(dir, "a.go")

	rewritten, ok := plan.Files[path]
	if !ok {
		t.Fatal("a.go was not rewritten")
	}

	// Statements and the end of each function, by kind and line. Rewriting
	// adds statements (a return, a panic) and repeats others, but each one
	// of the original stays on its line.
	positions := func(src []byte) (stmts map[string]bool, ends []int) {
		fset := token.NewFileSet()

		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatalf("the file does not parse: %v\n%s", err, src)
		}

		stmts = map[string]bool{}

		ast.Inspect(f, func(n ast.Node) bool {
			switch n.(type) {
			case *ast.ExprStmt, *ast.AssignStmt, *ast.IncDecStmt, *ast.ReturnStmt, *ast.DeferStmt, *ast.GoStmt, *ast.SendStmt, *ast.CaseClause:
				stmts[fmt.Sprintf("%T@%d", n, fset.Position(n.Pos()).Line)] = true
			case *ast.FuncDecl:
				ends = append(ends, fset.Position(n.End()).Line)
			}

			return true
		})

		return stmts, ends
	}

	wantStmts, wantEnds := positions([]byte(stmtSrc))
	gotStmts, gotEnds := positions(rewritten)

	for k := range wantStmts {
		if !gotStmts[k] {
			t.Errorf("%s moved", k)
		}
	}

	if !slices.Equal(wantEnds, gotEnds) {
		t.Errorf("function ends moved:\nwant %v\n got %v", wantEnds, gotEnds)
	}
}

// TestBuild_StatementSitesAreWrittenAsDesigned looks at the shape of the text.
func TestBuild_StatementSitesAreWrittenAsDesigned(t *testing.T) {
	t.Parallel()

	const src = `package m

func f() {}

func Proc() {
	f()
}

func Loop(xs []int) {
	for range xs {
		f()
	}
}

func If(c bool) {
	if c {
		f()
	}
}

func Sw(n int) {
	switch n {
	case 1:
		f()
	}
}

func Stmt() {
	f()
}
`

	_, dir, _, plan := buildPlan(t, map[string]string{"a.go": src})

	text := string(plan.Files[filepath.Join(dir, "a.go")])

	for _, want := range []string{
		"func Proc() { gomuRT.Hit(1, 1); if gomuRT.Active == ",
		"{ return };\n\t",
		"{ continue };\n\t",
		")) { gomuRT.Hit(7, 7); if gomuRT.Active != ",
		"gomuRT.Hit(9, 9); if gomuRT.Active == 9 { switch n {} } else { switch n {\n",
		"case gomuRT.Sel[int](11, gomuRT.Sel[int](12, 1, 0), 2): gomuRT.Hit(10, 10); if gomuRT.Active == ",
		"{ break };\n\t",
		"if gomuRT.Active != ",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the rewritten file lacks %q:\n%s", want, text)
		}
	}
}

const unreachableSrc = `package m

func Dead() int {
	return 1
	panic("dead")
}

func note(string) {}

func TermIf(n int) int {
	if n > 0 {
		return 1
	} else {
		return 2
	}
}

func Pan(n int) int {
	if n > 0 {
		return n
	}

	panic("negative")
}

func Sw(n int) int {
	switch {
	case n > 0:
		return 1
	default:
		return 2
	}
}

func NoValue(n int) {
	if n > 0 {
		note("x")
	}
}
`

// TestBuild_EndsAFunctionThatSkipsStatementsInAPanic covers the shapes where
// skipping a statement leaves a function without a terminating statement: the
// function ends in an unreachable panic rather than giving its sites up, while
// a function that returns nothing is left alone.
func TestBuild_EndsAFunctionThatSkipsStatementsInAPanic(t *testing.T) {
	t.Parallel()

	_, dir, inputs, plan := buildPlan(t, map[string]string{"a.go": unreachableSrc})

	for _, in := range inputs {
		if reason, ok := plan.Fallback[in.Index]; ok && strings.Contains(reason, "does not compile") {
			t.Errorf("%s at line %d: %s", in.Mutant.Description, in.Mutant.Line, reason)
		}
	}

	text := string(plan.Files[filepath.Join(dir, "a.go")])

	if got := strings.Count(text, `panic("gomu: unreachable")`); got != 4 {
		t.Errorf("%d unreachable panics, want 4 (Dead, TermIf, Pan, Sw):\n%s", got, text)
	}

	_, noValue, _ := strings.Cut(text, "func NoValue")
	if strings.Contains(noValue, "unreachable") {
		t.Errorf("a function that returns nothing needs no terminator:\n%s", text)
	}
}

// TestBuild_LeavesWhatItCannotSwitch lists the shapes that stay with the
// overlay and why.
func TestBuild_LeavesWhatItCannotSwitch(t *testing.T) {
	t.Parallel()

	_, _, inputs, plan := buildPlan(t, map[string]string{"a.go": stmtSrc})

	for _, tc := range []struct {
		needle, original, mutated, reason string
	}{
		{"const K = 3", "3", "4", "a constant declaration"},
		{"case 1:\n", "", "", ""},
		{"a := [...]string{2:", "2", "3", "array or slice literal"},
		{"switch i {", "", "", ""},
		{"A int", "`json:\"a\"`", "\"\"", "struct tag"},
		{"return 2.5, 3", "2.5", "0", "float literal returned as an interface"},
	} {
		if tc.original == "" {
			continue
		}

		line := lineOf(t, stmtSrc, tc.needle)

		reason, found := reasonAt(plan, inputs, line, tc.original, tc.mutated)
		if !found {
			t.Errorf("%s: no mutant %s -> %s", tc.needle, tc.original, tc.mutated)

			continue
		}

		if !strings.Contains(reason, tc.reason) {
			t.Errorf("%s: %s -> %s: reason %q, want one containing %q", tc.needle, tc.original, tc.mutated, reason, tc.reason)
		}
	}
}
