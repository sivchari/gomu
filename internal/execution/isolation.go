package execution

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/workspace"
)

// A copy keeps a mutant's writes out of later runs. The binary is still
// built from the source, so paths from runtime.Caller can reach that source.
const (
	// copyAttempts bounds how often a copy is made while the source keeps
	// changing, and copyPause the wait before the next one, which doubles up
	// to it: together about ten seconds.
	copyAttempts = 100
	copyPause    = 100 * time.Millisecond
)

// isolation says where a package's test processes run.
type isolation struct {
	// pool holds the copies; nil when the tests run in the source directory.
	pool *copyPool
	// rel is the package directory relative to the root of the copies.
	rel string
}

// copyPool makes the copies of one tree and hands them out, one process each.
type copyPool struct {
	root, base, skip string
	// copy is workspace.Copy, or what a test puts in its place.
	copy func(src, dir, skip string) (*workspace.Tree, error)

	mu   sync.Mutex
	free []*workspace.Tree
	made int
	// err is why the tree cannot be copied, once it could not for a reason that
	// stays.
	err error
}

// take returns a copy nothing else uses, making one if none is free.
func (p *copyPool) take() (*workspace.Tree, error) {
	p.mu.Lock()

	if err := p.err; err != nil {
		p.mu.Unlock()

		return nil, err
	}

	if n := len(p.free); n > 0 {
		tree := p.free[n-1]
		p.free = p.free[:n-1]
		p.mu.Unlock()

		return tree, nil
	}

	p.made++
	n := p.made
	p.mu.Unlock()

	// The last element of the path is the module's, since a test may look at
	// the name of the directory it is in.
	at := filepath.Join(p.base, strconv.Itoa(n))

	tree, err := p.copyTo(filepath.Join(at, filepath.Base(p.root)))
	if err != nil {
		_ = os.RemoveAll(at)

		// A source that kept changing may hold still for the next copy.
		if !errors.Is(err, workspace.ErrChanged) {
			p.mu.Lock()
			defer p.mu.Unlock()

			p.err = err
		}

		return nil, err
	}

	return tree, nil
}

// copyTo copies the tree to dir, again while the source changes under it, such
// as by a test that runs in it and removes a file it made.
func (p *copyPool) copyTo(dir string) (*workspace.Tree, error) {
	pause := time.Millisecond

	for attempt := 1; ; attempt++ {
		tree, err := p.copy(p.root, dir, p.skip)
		if err == nil {
			return tree, nil
		}

		_ = os.RemoveAll(dir)

		if attempt >= copyAttempts || !errors.Is(err, workspace.ErrChanged) {
			return nil, fmt.Errorf("failed to copy %s: %w", p.root, err)
		}

		time.Sleep(pause)
		pause = min(2*pause, copyPause)
	}
}

// put takes a copy back after a process of the package in rel has run in it,
// and reports whether it had to be restored. A copy that cannot be restored is
// removed and not used again.
func (p *copyPool) put(tree *workspace.Tree, rel string) bool {
	restored, err := tree.Reset(rel)
	if err != nil {
		_ = tree.Remove()

		return true
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	p.free = append(p.free, tree)

	return restored
}

// copies keeps the isolation of the packages of an Engine.
type copies struct {
	mu       sync.Mutex
	pools    map[string]*copyPool // by root
	packages map[string]*isolation
}

// isolationOf returns how the processes of the package in dir are kept apart,
// or nil when its baseline has not said.
func (e *Engine) isolationOf(dir string) *isolation {
	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	return e.copies.packages[dir]
}

func (e *Engine) setIsolation(dir string, s *isolation) {
	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	if e.copies.packages == nil {
		e.copies.packages = make(map[string]*isolation)
	}

	e.copies.packages[dir] = s
}

// poolFor returns the copies that serve the package in dir and where in them
// its directory is.
func (e *Engine) poolFor(dir string) (*copyPool, string, error) {
	root := copyRoot(dir)
	if root == "" {
		return nil, "", fmt.Errorf("execution: %s is in no module", dir)
	}

	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return nil, "", fmt.Errorf("execution: %w", err)
	}

	base := filepath.Join(e.overlay.baseDir, "copies")
	if err := os.MkdirAll(base, 0o750); err != nil {
		return nil, "", fmt.Errorf("execution: %w", err)
	}

	// A test that asks for its directory is told the path without links.
	resolved, err := filepath.EvalSymlinks(base)
	if err != nil {
		return nil, "", fmt.Errorf("execution: %w", err)
	}

	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	pool := e.copies.pools[root]
	if pool == nil {
		if e.copies.pools == nil {
			e.copies.pools = make(map[string]*copyPool)
		}

		skip := e.overlay.baseDir
		pool = &copyPool{root: root, base: filepath.Join(resolved, strconv.Itoa(len(e.copies.pools))), skip: skip, copy: workspace.Copy}
		e.copies.pools[root] = pool
	}

	return pool, rel, nil
}

// copyRoot returns the directory that is copied for the package in dir: that of
// its go.work file, if one above its module applies, and else that of its
// module.
func copyRoot(dir string) string {
	module := analysis.FindModuleRoot(dir)
	if module == "" {
		return ""
	}

	switch work := os.Getenv("GOWORK"); work {
	case "off":
	case "":
		for at := module; ; at = filepath.Dir(at) {
			if _, err := os.Stat(filepath.Join(at, "go.work")); err == nil {
				return at
			}

			if at == filepath.Dir(at) {
				break
			}
		}
	default:
		if rel, err := filepath.Rel(filepath.Dir(work), module); err == nil && filepath.IsLocal(rel) {
			return filepath.Dir(work)
		}
	}

	return module
}

// inPackage calls f with the directory in which a process of the tests of the
// package in dir is to run, once it may run.
func (e *Engine) inPackage(dir string, f func(dir string) mutation.Result) mutation.Result {
	s := e.isolationOf(dir)
	defer e.gate.acquire(e.memoryBound(dir))()

	if s == nil || s.pool == nil {
		return f(dir)
	}

	tree, err := s.pool.take()
	if err != nil {
		return mutation.Result{Status: mutation.StatusError, Error: err.Error()}
	}

	defer func() {
		if s.pool.put(tree, s.rel) {
			e.stats.restored.Add(1)
		}
	}()

	return f(filepath.Join(tree.Dir(), s.rel))
}

// probe checks whether a copy passes and skips the same tests as the source.
// The source and copy must run in turn because they can share resources.
func (r *run) probe(b binaryRun, original func() mutation.Result) (mutation.Result, time.Duration) {
	dir := b.dir

	pool, rel, err := r.e.poolFor(dir)
	if err != nil {
		r.e.runInPlace(dir, err.Error())

		return original(), 0
	}

	// Take the copy before the original can write into the source tree.
	tree, err := pool.take()
	if err != nil {
		r.e.runInPlace(dir, err.Error())

		return original(), 0
	}

	defer func() {
		if pool.put(tree, rel) {
			r.e.stats.restored.Add(1)
		}
	}()

	base := original()
	if base.Status != mutation.StatusSurvived || r.ctx.Err() != nil {
		return base, 0
	}

	took, reason := r.checkCopy(b, base, tree, rel)
	if reason != "" {
		r.e.runInPlace(dir, reason)

		return base, 0
	}

	r.e.setIsolation(dir, &isolation{pool: pool, rel: rel})

	return base, took
}

// checkCopy compares the configured runs and checks for skips that only verbose
// output reveals. A diagnostic run can rule out the copy but never fails the
// package's baseline.
func (r *run) checkCopy(b binaryRun, base mutation.Result, tree *workspace.Tree, rel string) (time.Duration, string) {
	at := filepath.Join(tree.Dir(), rel)
	run := r.copyBaseline(b, at)

	if reason := copyDifference(base, run); reason != "" {
		return 0, reason
	}

	took := time.Duration(run.ExecutionTime) * time.Millisecond
	if reportsSkips(b.args) {
		return took, ""
	}

	restored, err := tree.Reset(rel)
	if err != nil {
		return 0, "cannot restore the copy for the skip check: " + err.Error()
	}

	if restored {
		r.e.stats.restored.Add(1)
	}

	b.args = append(slices.Clone(b.args), "-test.v")
	verbose := r.runBinary(PhaseBaseline, b)

	if verbose.Status != mutation.StatusSurvived {
		return 0, "the verbose check for skipped tests did not pass in the source directory"
	}

	return took, copyDifference(verbose, r.copyBaseline(b, at))
}

// copyBaseline runs the baseline in the copy at dir and records its duration.
func (r *run) copyBaseline(b binaryRun, dir string) mutation.Result {
	defer r.e.gate.acquire(r.e.memoryBound(b.dir))()

	b.dir = dir
	start := time.Now()
	done := r.e.timing.Start(PhaseCopy.String())
	res := r.e.execute(r.ctx, b)

	done()
	r.e.stats.phases[PhaseCopy].runs.Add(1)
	r.e.stats.phases[PhaseCopy].nanos.Add(int64(time.Since(start)))

	return res
}

// reportsSkips reports whether the configured test binary prints skipped tests.
func reportsSkips(args []string) bool {
	for _, arg := range slices.Backward(args) {
		switch arg {
		case "-test.v", "-test.v=true", "-test.v=test2json":
			return true
		case "-test.v=false":
			return false
		}
	}

	return false
}

func copyDifference(base, run mutation.Result) string {
	if run.Status != mutation.StatusSurvived || !slices.Equal(skips(base.Output), skips(run.Output)) {
		return "the test suite behaves differently in a copy: " + difference(base, run)
	}

	return ""
}

// runInPlace lets the processes of the package in dir run in dir, for reason.
func (e *Engine) runInPlace(dir, reason string) {
	e.warnf("Note: the tests of %s run in the source directory, not in copies of it: %s\n", dir, reason)
	e.setIsolation(dir, &isolation{})
}

// skippedTest matches the line -test.v prints for a test or subtest that was
// skipped.
var skippedTest = regexp.MustCompile(`(?m)^\s*--- SKIP: (\S+)`)

// skips returns the names of the tests output says were skipped, sorted.
func skips(output string) []string {
	matches := skippedTest.FindAllStringSubmatch(output, -1)
	names := make([]string, 0, len(matches))

	for _, m := range matches {
		names = append(names, m[1])
	}

	slices.Sort(names)

	return names
}

// difference says in a line how run differs from base, which passed.
func difference(base, run mutation.Result) string {
	if run.Status == mutation.StatusSurvived {
		return "they skip " + strings.Join(skips(run.Output), ", ") + " instead of " +
			cmp.Or(strings.Join(skips(base.Output), ", "), "nothing")
	}

	for line := range strings.SplitSeq(excerpt(run.Output), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}

	return cmp.Or(run.Error, string(run.Status))
}

// removeCopies removes the copies and forgets how packages were kept apart.
func (e *Engine) removeCopies() {
	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	for _, pool := range e.copies.pools {
		for _, tree := range pool.free {
			_ = tree.Remove()
		}
	}

	e.copies.pools, e.copies.packages = nil, nil
}
