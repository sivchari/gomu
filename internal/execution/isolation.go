package execution

import (
	"cmp"
	"context"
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

// Test processes of different mutants run at the same time, and tests that make
// files of fixed names in their directory would fail for each other, which
// reads as a mutant killed. So each process runs in a copy of the module that no
// other process uses meanwhile, in the copy of its package's directory, and the
// copy is put back as it was before the next one gets it. The test binary is
// still the one built from the source directory, so what a test finds through
// runtime.Caller is there, not in the copy.
//
// Whether that gives the tests of a package what "go test" gives them is found
// with its baseline (see Engine.probe). Where it does not, they run in the
// source directory, as many at once as the default number of workers used to
// be; where they fail when several run at once although they pass alone, one
// process at a time.
const (
	// inPlaceProcesses is how many processes of a package run at once in its
	// source directory.
	inPlaceProcesses = 4
	// probeProcesses is how many processes the baseline of a package runs at
	// once to find out whether they disturb each other.
	probeProcesses = 4
	// copyAttempts bounds how often a copy is made while the source keeps
	// changing, and copyPause the wait before the next one, which doubles up
	// to it: together about ten seconds.
	copyAttempts = 100
	copyPause    = 100 * time.Millisecond
)

// isolation is how the test processes of one package are kept apart.
type isolation struct {
	// pool holds the copies; nil when the tests run in the source directory.
	pool *copyPool
	// rel is the package directory relative to the root of the copies.
	rel string
	// slots bounds the processes of the package that run at once; nil does not.
	slots chan struct{}
}

// acquire waits for the right to run a process of the package, and returns
// what gives it back.
func (s *isolation) acquire() func() {
	if s.slots == nil {
		return func() {}
	}

	s.slots <- struct{}{}

	return func() { <-s.slots }
}

// copyPool makes the copies of one tree and hands them out, one process each.
type copyPool struct {
	root, base, skip string
	// copy is workspace.Copy, or what a test puts in its place.
	copy func(src, dir, skip string) (*workspace.Tree, error)

	mu   sync.Mutex
	free []*workspace.Tree
	made int
	// took is how long the first copy made took.
	took time.Duration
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
	start := time.Now()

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

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.took == 0 {
		p.took = time.Since(start)
	}

	return tree, nil
}

// checkTime returns how long a check of copies for workers processes (see
// Engine.probe) is expected to take: a run of the tests, since it runs them at
// once, reading the source, and the copies it has yet to make, one after
// another.
func (p *copyPool) checkTime(run, read time.Duration, workers int) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()

	return run + read + time.Duration(max(0, probeCopies(workers)-p.made))*p.took
}

// probeCopies is how many copies a check for workers processes runs the tests
// in, beside the run in the source directory.
func probeCopies(workers int) int {
	return max(1, min(workers, probeProcesses)-1)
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
	before   map[string]workspace.Snapshot // by package, see Engine.keepSource
}

// keepSource notes how the source was before runs of the tests of the package
// in dir that decided nothing about it. A probe judges the writes from then on:
// what those runs made is there by the time it starts, and a test that makes a
// file only where there is none would not be seen to.
func (e *Engine) keepSource(dir string, before workspace.Snapshot) {
	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	if e.copies.before == nil {
		e.copies.before = make(map[string]workspace.Snapshot)
	}

	e.copies.before[dir] = before
}

// keptSource returns what keepSource noted for the package in dir.
func (e *Engine) keptSource(dir string) (workspace.Snapshot, bool) {
	e.copies.mu.Lock()
	defer e.copies.mu.Unlock()

	before, ok := e.copies.before[dir]

	return before, ok
}

// sourceBefore returns how the source was before the first run of the tests of
// the package in dir: as kept, or else as it is in pool now.
func (e *Engine) sourceBefore(dir string, pool *copyPool) (workspace.Snapshot, error) {
	if before, ok := e.keptSource(dir); ok {
		return before, nil
	}

	before, err := workspace.Take(pool.root, pool.skip)
	if err != nil {
		return before, fmt.Errorf("execution: %w", err)
	}

	return before, nil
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
	if s != nil {
		defer s.acquire()()
	}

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

// probe runs the baseline of the package in dir, and finds from it and from
// runs in copies how the processes of its tests are to be kept apart. run runs
// the tests once, with no mutant on and with -test.v, in the directory it is
// given; original is what run does in dir, with whatever else a baseline does.
// It returns the run of original.
//
// A copy is right when the tests pass in it and skip what they skip in dir.
// Several copies then run at once: tests that fail only so, twice, share
// something a copy does not separate, such as a port or a file of /tmp.
func (e *Engine) probe(ctx context.Context, dir string, workers int, original func() mutation.Result, run func(dir string) mutation.Result) mutation.Result {
	if s := e.isolationOf(dir); s != nil {
		return original()
	}

	pool, rel, err := e.poolFor(dir)
	if err != nil {
		e.runInPlace(dir, err.Error())

		return original()
	}

	at := probeCopies(workers)
	p := &probing{e: e, pool: pool, rel: rel, run: run, ownWrites: map[string]bool{}}

	p.before, err = e.sourceBefore(dir, pool)
	if err != nil {
		e.runInPlace(dir, err.Error())

		return original()
	}

	base, outputs, err := p.round(at, workers > 1, original)

	switch {
	case ctx.Err() != nil:
		return base
	case err != nil:
		e.runInPlace(dir, err.Error())

		return base
	}

	if base.Status == mutation.StatusSurvived && allAlike(base, outputs) {
		p.isolate(dir, base, false)

		return base
	}

	// Something failed with other processes running: find what fails alone.
	if base.Status != mutation.StatusSurvived {
		if base = original(); base.Status != mutation.StatusSurvived {
			return base
		}
	}

	_, alone, err := p.round(1, false, nil)

	switch {
	case ctx.Err() != nil:
	case err != nil:
		e.runInPlace(dir, err.Error())
	case !allAlike(base, alone):
		e.runInPlace(dir, "they do not do in a copy of the module what they do there: "+difference(base, alone[0]))
	case workers == 1:
		p.isolate(dir, base, false)
	default:
		again, others, err := p.round(at, true, original)
		together := err != nil || again.Status != mutation.StatusSurvived || !allAlike(base, others)

		if ctx.Err() == nil {
			p.isolate(dir, base, together)
		}
	}

	return base
}

// isolate lets the processes of the package in dir run in copies, one at a time
// when together is set, meaning they fail when several run at once, or when
// they write to the source. base is the run the tests in a copy have to be
// like.
func (p *probing) isolate(dir string, base mutation.Result, together bool) {
	var reason string

	if together {
		p.e.explain(dir)

		reason = "they fail when several run at once, although each runs in a copy of the module of its own"
	} else {
		reason = p.writesSource(base)
	}

	p.e.isolate(dir, p.pool, p.rel, reason)
}

// isolate lets the processes of the package in dir run in copies of pool, one
// at a time when there is a reason to.
func (e *Engine) isolate(dir string, pool *copyPool, rel, reason string) {
	s := &isolation{pool: pool, rel: rel}

	if reason != "" {
		s.slots = make(chan struct{}, 1)

		e.warnf("Note: the tests of %s run one process at a time: %s\n", dir, reason)
	}

	e.setIsolation(dir, s)
}

// writesSource says why the tests of the package are taken to write to the
// source when they run in a copy, or returns "".
//
// The source changes under a probe also when the run in the source directory
// writes by relative paths. A run in a copy writes such a file in the copy, so
// a changed file that no copy wrote counts against the package, whoever wrote
// it. Where the copies wrote them all, the tests may still write them by their
// full paths too, which shows when the source changes while only a copy runs.
func (p *probing) writesSource(base mutation.Result) string {
	const unknown = "it cannot be told whether their runs in copies wrote to the source: "

	changed, err := p.before.ChangedFiles()
	if err != nil {
		return unknown + err.Error()
	}

	if len(changed) == 0 {
		return ""
	}

	if i := slices.IndexFunc(changed, func(path string) bool { return !p.ownWrites[path] }); i >= 0 {
		return sourceWritten(changed[i])
	}

	alone, err := workspace.Take(p.pool.root, p.pool.skip)
	if err != nil {
		return unknown + err.Error()
	}

	_, runs, err := p.round(1, false, nil)
	if err != nil {
		return unknown + err.Error()
	}

	switch path, err := alone.Changed(); {
	case err != nil:
		return unknown + err.Error()
	case path != "":
		return sourceWritten(path)
	case !allAlike(base, runs):
		return unknown + "another run in a copy did not do what the first did: " + difference(base, runs[0])
	}

	return ""
}

// sourceWritten is the reason to run one process at a time for a write of path,
// a file of the source.
func sourceWritten(path string) string {
	return "files of the source directory changed while they ran in copies of it, such as " + path +
		", which they may reach by runtime.Caller or another full path"
}

// note records which of the files of the source that changed since the probe
// began the runs in trees wrote in their own copies. Only those below the
// package directory count, which is what a copy is put back below after a run.
func (p *probing) note(trees []*workspace.Tree) {
	// writesSource says so if the source cannot be read.
	changed, _ := p.before.ChangedFiles()

	for _, path := range changed {
		below := p.rel == "." || strings.HasPrefix(path, p.rel+string(filepath.Separator))
		if below && slices.ContainsFunc(trees, func(t *workspace.Tree) bool { return t.Wrote(path) }) {
			p.ownWrites[path] = true
		}
	}
}

// runInPlace lets the processes of the package in dir run in dir, for reason.
func (e *Engine) runInPlace(dir, reason string) {
	e.warnf("Note: the tests of %s run in the source directory, not in copies of it: %s\n", dir, reason)
	e.setIsolation(dir, &isolation{slots: make(chan struct{}, inPlaceProcesses)})
}

// probing is the runs of one probe.
type probing struct {
	e    *Engine
	pool *copyPool
	rel  string
	run  func(dir string) mutation.Result
	// before is the source as it was before the first run.
	before workspace.Snapshot
	// ownWrites are the files that runs in copies wrote in their copies.
	ownWrites map[string]bool
}

// round runs the tests in n copies, and original if it is not nil, all at once
// when together is set. It returns the run of original and those in the copies.
func (p *probing) round(n int, together bool, original func() mutation.Result) (mutation.Result, []mutation.Result, error) {
	var (
		wg      sync.WaitGroup
		base    mutation.Result
		results = make([]mutation.Result, n)
		taken   = make([]*workspace.Tree, n)
	)

	for i := range taken {
		tree, err := p.pool.take()
		if err != nil {
			for _, t := range taken[:i] {
				p.pool.put(t, p.rel)
			}

			if original != nil {
				base = original()
			}

			return base, nil, err
		}

		taken[i] = tree
	}

	do := func(f func()) {
		if together {
			wg.Go(f)
		} else {
			f()
		}
	}

	if original != nil {
		do(func() { base = original() })
	}

	for i, tree := range taken {
		do(func() { results[i] = p.run(filepath.Join(tree.Dir(), p.rel)) })
	}

	wg.Wait()

	// Before the copies are put back, and with every run over.
	p.note(taken)

	for _, tree := range taken {
		if p.pool.put(tree, p.rel) {
			p.e.stats.restored.Add(1)
		}
	}

	return base, results, nil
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

// allAlike reports whether every run passed and skipped what base did.
func allAlike(base mutation.Result, runs []mutation.Result) bool {
	want := skips(base.Output)

	return !slices.ContainsFunc(runs, func(r mutation.Result) bool {
		return r.Status != mutation.StatusSurvived || !slices.Equal(skips(r.Output), want)
	})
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

	e.copies.pools, e.copies.packages, e.copies.before = nil, nil, nil
}
