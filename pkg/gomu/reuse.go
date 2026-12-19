package gomu

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/sivchari/gomu/internal/analysis"
	"github.com/sivchari/gomu/internal/buildflags"
	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/results"
)

// packageRun is the mutants of one package directory in a run, and what it
// takes to store their results once the package is done.
type packageRun struct {
	dir string
	// hash is the hash of the package's inputs, or "" when they cannot be
	// hashed, in which case nothing is reused or stored for it.
	hash string
	// files are the files of the package that have mutants, relative to the
	// module root.
	files []string
	// members are the indexes of the package's mutants in the run.
	members []int
	// pending is how many of them still have to be run.
	pending int
}

// reusePlan says, for the mutants of a run, which verdicts are taken over from
// the last run and which mutants have to run.
type reusePlan struct {
	mutants []mutation.Mutant
	// results holds one result per mutant: reused ones are final, the others
	// are filled in as they are decided.
	results []mutation.Result
	// toRun are the indexes of the mutants that have to run.
	toRun []int
	// killers maps the ID of a mutant that has to run to the test that killed
	// it in the last run.
	killers  map[string]string
	packages []*packageRun
	pkgOf    []*packageRun
	reused   int
}

// optionsKey describes the options of a run that can change a verdict, for the
// hash of a package's inputs.
func optionsKey(opts *RunOptions) string {
	mode := opts.Engine
	if mode == "" {
		mode = "schemata"
	}

	return strings.Join([]string{
		"gomu=" + results.ToolVersion(),
		"engine=" + mode,
		"select-tests=" + strconv.FormatBool(!opts.NoTestSelection),
		"timeout=" + strconv.Itoa(opts.Timeout) + "/" + strconv.FormatBool(opts.TimeoutSet),
		"args=" + strings.Join(opts.TestArgs, "\x00"),
	}, "\n")
}

// planReuse decides for every mutant whether the last run's verdict is taken
// over. That is so when the store has a verdict for the mutant's ID that was
// reached with the same package inputs, and the verdict is one that says
// something (never an ERROR). Every other mutant runs, the one that was killed
// before with a hint at which test to try first.
//
// scope is the directory the go command lists packages under and root the
// module root that file names in the store are relative to.
func (e *Engine) planReuse(mutants []mutation.Mutant, opts *RunOptions, scope, root string) *reusePlan {
	plan := &reusePlan{
		mutants: mutants,
		results: make([]mutation.Result, len(mutants)),
		killers: make(map[string]string),
		pkgOf:   make([]*packageRun, len(mutants)),
	}

	byDir := make(map[string]*packageRun)

	for i, m := range mutants {
		dir := filepath.Dir(m.FilePath)

		p := byDir[dir]
		if p == nil {
			p = &packageRun{dir: dir}
			byDir[dir] = p

			plan.packages = append(plan.packages, p)
		}

		if rel := results.Relative(root, m.FilePath); !slices.Contains(p.files, rel) {
			p.files = append(p.files, rel)
		}

		p.members = append(p.members, i)
		plan.pkgOf[i] = p
	}

	e.hashPackages(plan.packages, opts, scope)

	for i, m := range mutants {
		p := plan.pkgOf[i]

		entry, found := results.Entry{}, false
		if e.store != nil && !opts.Fresh {
			entry, found = e.store.Lookup(m.ID)
		}

		if found && p.hash != "" && entry.InputHash == p.hash && results.Reusable(entry.Status) {
			plan.results[i] = entry.Result(m)
			plan.reused++

			continue
		}

		if found && entry.Status == mutation.StatusKilled && entry.KilledBy != "" {
			plan.killers[m.ID] = entry.KilledBy
		}

		plan.results[i] = mutation.Result{Mutant: m, Status: mutation.StatusError, Error: "not executed"}
		plan.toRun = append(plan.toRun, i)
		p.pending++
	}

	return plan
}

// hashPackages computes the input hash of each package. A package whose inputs
// cannot be hashed keeps an empty hash.
func (e *Engine) hashPackages(packages []*packageRun, opts *RunOptions, scope string) {
	hasher, err := analysis.NewInputHasher(scope, buildflags.Discovery(opts.TestArgs), os.Environ(), optionsKey(opts))
	if err != nil {
		log.Printf("Warning: results are neither reused nor stored: %v", err)

		return
	}

	for _, p := range packages {
		hash, err := hasher.PackageHash(p.dir)
		if err != nil {
			if opts.Verbose {
				log.Printf("Warning: results of %s are neither reused nor stored: %v", p.dir, err)
			}

			continue
		}

		p.hash = hash
	}
}

// store records the results of p, whose mutants have all been decided, and
// writes the store to disk, so that a run interrupted later still keeps them.
func (e *Engine) storePackage(p *packageRun, plan *reusePlan, root string, verbose bool) {
	if e.store == nil || p.hash == "" {
		return
	}

	entries := make([]results.Entry, 0, len(p.members))

	for _, i := range p.members {
		if r := plan.results[i]; results.Reusable(r.Status) {
			entries = append(entries, results.NewEntry(root, r, p.hash))
		}
	}

	e.store.Replace(p.files, entries)

	if err := e.store.Save(); err != nil && verbose {
		log.Printf("Warning: failed to save the results: %v", err)
	}
}

// groupDigits writes n with a comma between thousands.
func groupDigits(n int) string {
	s := strconv.Itoa(n)

	var b strings.Builder

	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}

		b.WriteRune(c)
	}

	return b.String()
}

// reuseSummary is the line that says how many results were taken over.
func reuseSummary(reused, total int) string {
	return fmt.Sprintf("Reused %s of %s results from the last run; --fresh reruns them", groupDigits(reused), groupDigits(total))
}
