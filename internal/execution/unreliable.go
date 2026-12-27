package execution

import (
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
)

// A test that fails without any mutation in one run and passes so in another
// says nothing about a mutant by failing with it. It is left out of the runs of
// its package, without a run made to find such tests: what the runs of all
// tests that there are anyway show is all that is known.

// UnreliableTest is a test that was left out.
type UnreliableTest struct {
	// Dir is the package directory and Name the test function.
	Dir, Name string
	// Excerpt is the first lines of the output of a run it failed in.
	Excerpt string
}

// seen is what the runs of the tests of a package without a mutant showed. The
// build of all mutants is not the original program: a test that fails in it is
// unreliable only if it passes in it too, while a failure on the original counts
// whichever build the test passed in.
type seen struct {
	// passed holds every test seen to pass, built those that did in the build
	// of all mutants that is being run.
	passed, built map[string]bool
	// failed holds the excerpt of a failure on the original of each test that
	// had one, builtFailed of each that had one in that build.
	failed, builtFailed map[string]string
	// took is how long the slowest of the runs that passed took.
	took time.Duration
}

// newSeen returns a seen of no run.
func newSeen() *seen {
	return &seen{
		passed: make(map[string]bool), built: make(map[string]bool),
		failed: make(map[string]string), builtFailed: make(map[string]string),
	}
}

// unreliable maps each test that both failed and passed to the excerpt of a
// failure.
func (s *seen) unreliable() map[string]string {
	tests := make(map[string]string)

	for name, failure := range s.builtFailed {
		if s.built[name] {
			tests[name] = failure
		}
	}

	for name, failure := range s.failed {
		if s.passed[name] {
			tests[name] = failure
		}
	}

	return tests
}

// passedLine matches the line -test.v prints for a top-level test that passed.
var passedLine = regexp.MustCompile(`(?m)^--- PASS: (\S+)`)

// notePasses records what passed in res, a run of all tests of the package in
// dir with no mutant on, and returns what was seen of the package. e.checkMu
// must be held.
func (e *Engine) notePasses(dir string, res mutation.Result) *seen {
	s := e.seen[dir]
	if s == nil {
		s = newSeen()
		e.seen[dir] = s
	}

	for _, m := range passedLine.FindAllStringSubmatch(res.Output, -1) {
		s.passed[m[1]] = true
	}

	if res.Status == mutation.StatusSurvived {
		s.took = max(s.took, time.Duration(res.ExecutionTime)*time.Millisecond)
	}

	return s
}

// observe notes what res, a run of all tests of the package in dir in the build
// of all mutants with none switched on, showed. Its failures count only where
// inSource is set: a run in the source directory. What fails in a copy of the
// module only may depend on where it is, which running there again settles.
func (e *Engine) observe(dir string, res mutation.Result, inSource bool) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	s := e.notePasses(dir, res)

	for _, m := range passedLine.FindAllStringSubmatch(res.Output, -1) {
		s.built[m[1]] = true
	}

	if !inSource {
		return
	}

	for _, m := range failedTest.FindAllStringSubmatch(res.Output, -1) {
		s.builtFailed[m[1]] = excerpt(res.Output)
	}
}

// observeOriginal is observe for a "go test" of the original package.
func (e *Engine) observeOriginal(dir string, res mutation.Result) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	s := e.notePasses(dir, res)

	for _, m := range failedTest.FindAllStringSubmatch(res.Output, -1) {
		s.failed[m[1]] = excerpt(res.Output)
	}
}

// explain forgets the failures seen of the package in dir, which how it runs
// from now on does away with.
func (e *Engine) explain(dir string) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	if s := e.seen[dir]; s != nil {
		clear(s.failed)
		clear(s.builtFailed)
	}
}

// explainBuild settles what the runs of the build of all mutants of the package
// in dir showed, after one of them failed: a test that failed there and never
// passed there says nothing by that. Later runs, which may be of another build,
// are counted by themselves.
func (e *Engine) explainBuild(dir string) {
	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	s := e.seen[dir]
	if s == nil {
		return
	}

	for name, failure := range s.builtFailed {
		if s.built[name] {
			s.failed[name] = failure
		}
	}

	clear(s.builtFailed)
	clear(s.built)
}

// UnreliableIn returns the names of the tests of the package in dir that both
// failed and passed without a mutant, sorted.
func (e *Engine) UnreliableIn(dir string) []string {
	return slices.Sorted(maps.Keys(e.UnreliableExcerpts(dir)))
}

// UnreliableExcerpts maps the tests of UnreliableIn(dir) to the excerpt of a
// failure.
func (e *Engine) UnreliableExcerpts(dir string) map[string]string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	s := e.seen[dir]
	if s == nil {
		return nil
	}

	tests := s.unreliable()
	if len(tests) == 0 {
		return nil
	}

	return tests
}

// LeaveOutKnown takes the tests of the package in dir that an earlier run found
// unreliable, mapped to the excerpt of a failure, as unreliable in this one.
func (e *Engine) LeaveOutKnown(dir string, tests map[string]string) {
	if len(tests) == 0 {
		return
	}

	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	s := newSeen()
	for name, failure := range tests {
		s.passed[name], s.failed[name] = true, failure
	}

	e.seen[dir] = s
}

// Unreliable returns the tests that were left out, ordered by package
// directory and name.
func (e *Engine) Unreliable() []UnreliableTest {
	e.checkMu.Lock()
	dirs := slices.Sorted(maps.Keys(e.seen))
	e.checkMu.Unlock()

	var tests []UnreliableTest

	for _, dir := range dirs {
		excerpts := e.UnreliableExcerpts(dir)
		for _, name := range slices.Sorted(maps.Keys(excerpts)) {
			tests = append(tests, UnreliableTest{Dir: dir, Name: name, Excerpt: excerpts[name]})
		}
	}

	return tests
}

// passedElsewhere reports whether every test that failed in res, a run of the
// package in dir, is unreliable, and returns how long the slowest run of all
// tests that passed took. A failure that names no test is not.
func (e *Engine) passedElsewhere(dir string, res mutation.Result) (time.Duration, bool) {
	failed := failedTest.FindAllStringSubmatch(res.Output, -1)
	if res.Status != mutation.StatusKilled || len(failed) == 0 {
		return 0, false
	}

	unreliable := e.UnreliableIn(dir)

	for _, m := range failed {
		if !slices.Contains(unreliable, m[1]) {
			return 0, false
		}
	}

	e.checkMu.Lock()
	defer e.checkMu.Unlock()

	return e.seen[dir].took, true
}

// leaveOut returns args, the flags of a run of the tests of the package in dir,
// with flag, "-skip=" or "-test.skip=", leaving out the unreliable ones.
func (e *Engine) leaveOut(dir, flag string, args []string) []string {
	names := e.UnreliableIn(dir)
	if len(names) == 0 {
		return args
	}

	for i, name := range names {
		names[i] = regexp.QuoteMeta(name)
	}

	pattern := "^(" + strings.Join(names, "|") + ")$"

	// The last flag counts, so what the user's one leaves out is taken along.
	own, _ := buildflags.TestBinary(e.testArgs)
	for _, arg := range own {
		if user, ok := strings.CutPrefix(arg, "-test.skip="); ok {
			pattern = user + "|" + pattern
		}
	}

	return append(slices.Clip(args), flag+pattern)
}

// judged takes from res, the result of a mutant, what leaving out unreliable
// tests takes from it.
func (e *Engine) judged(res mutation.Result) mutation.Result {
	path, err := filepath.Abs(res.Mutant.FilePath)
	if err != nil {
		return res
	}

	names := e.UnreliableIn(filepath.Dir(path))
	if len(names) == 0 {
		return res
	}

	unreliable := func(name string) bool { return slices.Contains(names, name) }
	only := len(res.CoveredBy) > 0 && !slices.ContainsFunc(res.CoveredBy, func(n string) bool { return !unreliable(n) })

	switch {
	// A kill by one that was not known to be unreliable then, or a run that
	// left no test.
	case res.Status == mutation.StatusKilled && unreliable(res.KilledBy), res.Status == mutation.StatusError && only:
		by := res.KilledBy
		if only {
			by = strings.Join(res.CoveredBy, ", ")
		}

		res.Status, res.KilledBy = mutation.StatusError, ""
		res.Error = "only " + by + " can tell, which also fails without any mutation"
	case res.Status == mutation.StatusSurvived && len(res.CoveredBy) == 0:
		// Every test ran for it.
		res.LeftOut = names
	case res.Status == mutation.StatusSurvived:
		for _, name := range res.CoveredBy {
			if unreliable(name) {
				res.LeftOut = append(res.LeftOut, name)
			}
		}
	}

	return res
}
