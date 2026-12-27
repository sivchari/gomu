package execution

import (
	"encoding/json"
	"fmt"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/mutation"
)

// The bound on the memory a test process with a mutant on may hold.
//
// A mutant can make a loop append for ever, which takes the memory of the
// machine long before any time limit ends it. A file that exists only in the
// build overlay is added to the package under test; it makes the test binary
// exit once the Go runtime holds more than GOMU_MEMORY_LIMIT bytes. Memory the
// runtime does not manage (cgo, mmap, the race detector's) is not counted.
//
// What a package needs is found with its baseline: the run with no mutant on is
// bounded too, and repeated with a higher bound if it is stopped. Mutants get
// memoryFactor times the bound under which the original passed, so a test that
// holds much memory on its own never decides a mutant's verdict.
const (
	memoryEnv      = "GOMU_MEMORY_LIMIT"
	memoryExitCode = 88
	memoryMessage  = "gomu: the process held more memory than allowed"

	// memoryMin is the least a mutant is given.
	memoryMin    = 1 << 30
	memoryFactor = 4
	// memoryMaxBaseline is the highest bound a baseline is tried with.
	memoryMaxBaseline = 16 << 30
)

// ErrorMemoryLimit is the Error of a result, of status TIMED_OUT, whose test
// process was stopped for the memory it held. No test failed.
const ErrorMemoryLimit = "The mutated code held more memory than allowed"

// memoryFile is the name of the file added to the package under test. It sorts
// before the package's own files, so the bound is in place before their
// variables are initialized.
const memoryFile = "0_gomu_memory.go"

// memorySource is the added file, without its package clause. The imports are
// renamed so that nothing the package declares can clash with them. The watcher
// is a timer and not a goroutine, so a test that counts goroutines does not see
// it, and it reuses the timer, so a test that counts allocations does not
// either.
//
// The runtime does not report a deadlock while any timer is set, so the timer
// is let go once nothing has been allocated for a while, and set again after
// the next collection, which a process that grows makes. A test that turns the
// collector off and only then, after such a while, allocates without end is
// left to the time limit.
var memorySource = `
import (
	gomuos "os"
	gomuruntime "runtime"
	gomumetrics "runtime/metrics"
	gomustrconv "strconv"
	gomusync "sync"
	gomutime "time"
)

// gomuCollected is never used, so that each collection finds it unused and
// runs its finalizer. It holds a pointer to be allocated on its own.
type gomuCollected struct{ _ *byte }

var _ = gomuWatchMemory()

func gomuWatchMemory() (none struct{}) {
	limit, err := gomustrconv.ParseUint(gomuos.Getenv("` + memoryEnv + `"), 10, 64)
	if err != nil || limit == 0 {
		return
	}

	samples := []gomumetrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}, {Name: "/gc/heap/allocs:bytes"}}

	var (
		mu    gomusync.Mutex
		timer *gomutime.Timer
		// armed is set while the timer is, and quiet counts the looks in a row
		// that found nothing newly allocated.
		armed     = true
		quiet     int
		allocated uint64
	)

	mu.Lock()
	defer mu.Unlock()

	timer = gomutime.AfterFunc(20*gomutime.Millisecond, func() {
		mu.Lock()
		defer mu.Unlock()

		gomumetrics.Read(samples)

		if samples[0].Value.Uint64()-samples[1].Value.Uint64() > limit {
			// Descriptor 2, which a test that replaced os.Stderr does not own.
			_, _ = gomuos.NewFile(2, "stderr").WriteString("` + memoryMessage + `\n")
			gomuos.Exit(` + strconv.Itoa(memoryExitCode) + `)
		}

		if n := samples[2].Value.Uint64(); n != allocated {
			allocated, quiet = n, 0
		} else {
			quiet++
		}

		if armed = quiet < 5; armed {
			timer.Reset(20 * gomutime.Millisecond)
		}
	})

	var collected func(*gomuCollected)

	collected = func(c *gomuCollected) {
		mu.Lock()
		if !armed {
			armed, quiet = true, 0
			timer.Reset(20 * gomutime.Millisecond)
		}
		mu.Unlock()

		gomuruntime.SetFinalizer(c, collected)
	}

	gomuruntime.SetFinalizer(new(gomuCollected), collected)

	return
}
`

// overMemory reports whether the output of a failed run says that a test
// binary was stopped for its memory. The exit status does not tell: "go test"
// does not report it, and a test that runs its own binary again fails with its
// own status when that process is stopped, which is no verdict of the test's.
func overMemory(output string) bool {
	return strings.Contains(output, memoryMessage)
}

// memoryOverlay writes into stage the file that bounds the memory and the CPU
// time of the tests of the package in dir, and returns where it belongs and
// where it was written. hint is a file of the package. Both are empty when the
// package cannot be given the file, and its tests then run with no bound.
func memoryOverlay(dir, hint, stage string) (path, staged string, err error) {
	path = filepath.Join(dir, memoryFile)

	name := packageName(dir, hint)
	if _, statErr := os.Lstat(path); statErr == nil || name == "" {
		return "", "", nil
	}

	staged = filepath.Join(stage, memoryFile)
	cpuImports, cpuDecls := cpuSource(build.Default.GOOS)
	src := "// Code generated by gomu; DO NOT EDIT.\n\npackage " + name + "\n" + cpuImports + memorySource + cpuDecls

	if err := os.WriteFile(staged, []byte(src), 0o600); err != nil {
		return "", "", fmt.Errorf("failed to write the memory watcher: %w", err)
	}

	return path, staged, nil
}

// packageName returns the name of the package in dir as a build sees it, so
// that a file excluded from it does not give its own, or else that of hint,
// which only says it when it is a file of dir.
func packageName(dir, hint string) string {
	if pkg, err := build.ImportDir(dir, 0); err == nil {
		return pkg.Name
	}

	if filepath.Dir(hint) != dir {
		return ""
	}

	file, err := parser.ParseFile(token.NewFileSet(), hint, nil, parser.PackageClauseOnly)
	if err != nil {
		return ""
	}

	return file.Name.Name
}

// baselineOverlay stages the overlay that adds the memory watcher, and nothing
// else, to the package in dir, and returns its path, or "" if the package
// cannot be given the watcher.
func (e *Engine) baselineOverlay(dir, hint string) (string, error) {
	stage, err := os.MkdirTemp(e.overlay.baseDir, "baseline_")
	if err != nil {
		return "", fmt.Errorf("failed to create the stage directory: %w", err)
	}

	path, staged, err := memoryOverlay(dir, hint, stage)
	if err != nil || path == "" {
		return "", err
	}

	overlayPath := filepath.Join(stage, "overlay.json")
	if err := writeOverlay(overlayPath, map[string]string{path: staged}); err != nil {
		return "", err
	}

	return overlayPath, nil
}

// writeOverlay writes the overlay.json that replaces the keys of replace with
// their values.
func writeOverlay(path string, replace map[string]string) error {
	data, err := json.Marshal(OverlayConfig{Replace: replace})
	if err != nil {
		return fmt.Errorf("failed to marshal the overlay: %w", err)
	}

	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("failed to write the overlay: %w", err)
	}

	return nil
}

// memoryBound returns the bound of the mutants of the package in dir, in bytes;
// zero sets none.
func (e *Engine) memoryBound(dir string) int64 {
	if v, ok := e.memory.Load(dir); ok {
		if bound, ok := v.(int64); ok {
			return bound
		}
	}

	return memoryMin
}

// measureMemory runs the baseline of the package in dir with run, which is
// given the bound to run it under, raising the bound until the tests are not
// stopped for their memory. It sets the bound of the package's mutants and
// returns the last run.
func (e *Engine) measureMemory(dir string, run func(bound int64) mutation.Result) mutation.Result {
	for bound := int64(memoryMin / memoryFactor); bound <= memoryMaxBaseline; bound *= memoryFactor {
		res := run(bound)
		if res.Error != ErrorMemoryLimit {
			e.memory.Store(dir, bound*memoryFactor)

			return res
		}
	}

	e.warnf("Warning: the tests of %s hold more than %d GiB; its mutants run with no bound on memory\n", dir, int64(memoryMaxBaseline)>>30)
	e.memory.Store(dir, int64(0))

	return run(0)
}
