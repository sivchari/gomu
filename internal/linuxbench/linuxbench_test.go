// Package linuxbench_test measures two gomu builds against each other on the
// GitHub ubuntu runner. It is a throwaway and is never merged.
package linuxbench_test

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	mainCommit  = "2588831271abfc49a684ef4d5349409890858080"
	prCommit    = "cbdc5b3aec9223c776705b0912fc1d1d6c5069b6"
	cobraCommit = "746ef07"
	gomuRepo    = "https://github.com/sivchari/gomu"
	cobraRepo   = "https://github.com/spf13/cobra"

	forceEnv = "GOMU_LINUXBENCH"
	repsEnv  = "GOMU_LINUXBENCH_REPS"

	// budget keeps the test under the 11 minutes after which go test kills
	// the binary, counted from the start of the binary.
	budget = 10*time.Minute + 30*time.Second
	// longestWait is how long after its start the test still waits for the
	// other packages.
	longestWait = 7 * time.Minute
	quietFor    = 15 * time.Second

	defaultPairs = 11
	secondPairs  = 5

	kindFresh  = "fresh"
	kindSecond = "second"
)

var started = time.Now()

func enabled() bool {
	return os.Getenv("GITHUB_ACTIONS") == "true" || os.Getenv(forceEnv) != ""
}

func TestMain(m *testing.M) {
	flag.Parse()

	if enabled() {
		// The alarm of the default -timeout would fire before the budget is
		// spent; go test still kills the binary a minute after it.
		if err := flag.Set("test.timeout", "0"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}

	os.Exit(m.Run())
}

type build struct {
	name, path string
}

type benchCase struct {
	name, dir string
	args      []string
}

type sample struct {
	wall, cpu time.Duration
}

type config struct {
	c       benchCase
	workers int
	// samples holds, by kind, one pair per entry: main first, then pr.
	samples map[string][][2]sample
}

// verdicts collects what every run of a case said about each mutant.
type verdicts struct {
	runs    []string
	mutants map[string]map[string][]string
}

type bench struct {
	t        *testing.T
	ctx      context.Context
	env      []string
	builds   [2]build
	verdicts map[string]*verdicts
}

func TestSmallRunsOnLinux(t *testing.T) {
	if !enabled() {
		t.Skip("measures on GitHub Actions; set " + forceEnv + " to run it here")
	}

	pairs := defaultPairs

	if v := os.Getenv(repsEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			t.Fatalf("%s=%q: want a positive number", repsEnv, v)
		}

		pairs = n
	}

	ctx, cancel := context.WithDeadline(context.Background(), started.Add(budget))
	defer cancel()

	waitForOtherPackages(ctx, t)

	b := &bench{t: t, ctx: ctx, env: plainEnv(), verdicts: map[string]*verdicts{}}
	tmp := t.TempDir()

	tmp, err := filepath.EvalSymlinks(tmp)
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("LINUXBENCH %s cpus=%d load=%s", strings.TrimSpace(b.command(tmp, "go", "version")),
		runtime.NumCPU(), loadavg())

	b.builds = b.buildGomu(tmp)
	cases := []benchCase{b.cobraCase(tmp), b.smallCase(tmp)}

	var configs []*config

	for _, c := range cases {
		b.verdicts[c.name] = &verdicts{mutants: map[string]map[string][]string{}}

		for _, workers := range []int{2, 4} {
			configs = append(configs, &config{c: c, workers: workers, samples: map[string][][2]sample{}})
		}
	}

	b.measure(configs, pairs)
	b.report(cases, configs)
}

// measure warms both builds up and then takes the alternating pairs, one of
// every config per round, so that running out of time shortens all alike.
func (b *bench) measure(configs []*config, pairs int) {
	for _, cfg := range configs {
		for i := range b.builds {
			if _, ok := b.gomu(cfg, i, kindFresh, "warmup"); !ok {
				return
			}
		}
	}

	var last time.Duration

	for pair := range pairs {
		left := time.Until(started.Add(budget))
		if pair > 0 && left < last*5/4 {
			b.t.Logf("LINUXBENCH stopping after %d of %d pairs, %s left", pair, pairs, left.Round(time.Second))

			return
		}

		start := time.Now()

		for _, cfg := range configs {
			if !b.pair(cfg, pair) {
				return
			}
		}

		last = time.Since(start)
		b.t.Logf("LINUXBENCH pair %d/%d took %s, load=%s", pair+1, pairs, last.Round(time.Second), loadavg())
	}
}

// pair runs both builds once, in the other order in every other pair.
func (b *bench) pair(cfg *config, pair int) bool {
	order := []int{0, 1}
	if pair%2 == 1 {
		order = []int{1, 0}
	}

	var fresh, second [2]sample

	for _, i := range order {
		label := fmt.Sprintf("pair%d", pair+1)

		var ok bool

		if fresh[i], ok = b.gomu(cfg, i, kindFresh, label); !ok {
			return false
		}

		if pair < secondPairs {
			if second[i], ok = b.gomu(cfg, i, kindSecond, label); !ok {
				return false
			}
		}
	}

	cfg.samples[kindFresh] = append(cfg.samples[kindFresh], fresh)

	if pair < secondPairs {
		cfg.samples[kindSecond] = append(cfg.samples[kindSecond], second)
	}

	return true
}

// gomu runs one build once on the case of cfg. A fresh run starts without
// stored results; a second run reuses those of the run before it.
func (b *bench) gomu(cfg *config, i int, kind, label string) (sample, bool) {
	dir := cfg.c.dir
	args := append([]string{"run", "--output", "json", "--fail-on-gate=false", "-v", "--workers", strconv.Itoa(cfg.workers)}, cfg.c.args...)

	if kind == kindFresh {
		args = append(args, "--fresh")

		if err := os.RemoveAll(filepath.Join(dir, ".gomu")); err != nil {
			b.t.Errorf("remove .gomu: %v", err)

			return sample{}, false
		}
	}

	report := filepath.Join(dir, "mutation-report.json")
	if err := os.RemoveAll(report); err != nil {
		b.t.Errorf("remove report: %v", err)

		return sample{}, false
	}

	name := fmt.Sprintf("%s/w%d/%s/%s/%s", cfg.c.name, cfg.workers, b.builds[i].name, kind, label)

	cmd := exec.CommandContext(b.ctx, b.builds[i].path, args...)
	cmd.Dir = dir
	cmd.Env = b.env
	cmd.WaitDelay = 5 * time.Second

	start := time.Now()
	out, err := cmd.CombinedOutput()
	s := sample{wall: time.Since(start)}

	if b.ctx.Err() != nil {
		b.t.Logf("LINUXBENCH out of time in %s", name)

		return sample{}, false
	}

	if err != nil {
		b.t.Errorf("%s: %v\n%s", name, err, tail(out))

		return sample{}, false
	}

	s.cpu = cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()

	if err := b.verdicts[cfg.c.name].add(report, name); err != nil {
		b.t.Errorf("%s: %v\n%s", name, err, tail(out))

		return sample{}, false
	}

	return s, true
}

func (v *verdicts) add(report, run string) error {
	data, err := os.ReadFile(report)
	if err != nil {
		return fmt.Errorf("read report: %w", err)
	}

	var parsed struct {
		Results []struct {
			Mutant struct {
				FilePath string `json:"filePath"`
				Line     int    `json:"line"`
				Column   int    `json:"column"`
				Type     string `json:"type"`
				Original string `json:"original"`
				Mutated  string `json:"mutated"`
			} `json:"mutant"`
			Status string `json:"status"`
		} `json:"results"`
	}

	if err := json.Unmarshal(data, &parsed); err != nil {
		return fmt.Errorf("parse report: %w", err)
	}

	if len(parsed.Results) == 0 {
		return fmt.Errorf("no results in the report")
	}

	v.runs = append(v.runs, run)

	for _, r := range parsed.Results {
		m := r.Mutant
		key := fmt.Sprintf("%s:%d:%d %s %q->%q", filepath.Base(m.FilePath), m.Line, m.Column, m.Type, m.Original, m.Mutated)

		if v.mutants[key] == nil {
			v.mutants[key] = map[string][]string{}
		}

		v.mutants[key][r.Status] = append(v.mutants[key][r.Status], run)
	}

	return nil
}

func (b *bench) report(cases []benchCase, configs []*config) {
	var out strings.Builder

	fmt.Fprintf(&out, "LINUXBENCH RESULT cpus=%d load=%s (wall and cpu are median/min/max in seconds; cpu is user+sys of gomu and the children it waited for)\n",
		runtime.NumCPU(), loadavg())

	for _, cfg := range configs {
		for _, kind := range []string{kindFresh, kindSecond} {
			pairs := cfg.samples[kind]
			if len(pairs) == 0 {
				fmt.Fprintf(&out, "case=%s workers=%d run=%s: no complete pair\n", cfg.c.name, cfg.workers, kind)

				continue
			}

			for i, bd := range b.builds {
				var walls, cpus []float64

				for _, p := range pairs {
					walls = append(walls, p[i].wall.Seconds())
					cpus = append(cpus, p[i].cpu.Seconds())
				}

				fmt.Fprintf(&out, "case=%s workers=%d run=%s build=%s n=%d wall %s cpu %s | walls in order %s\n",
					cfg.c.name, cfg.workers, kind, bd.name, len(pairs), spread(walls), spread(cpus), list(walls))
			}

			var wallDiffs, cpuDiffs []float64

			faster := 0

			for _, p := range pairs {
				wallDiffs = append(wallDiffs, (p[1].wall - p[0].wall).Seconds())
				cpuDiffs = append(cpuDiffs, (p[1].cpu - p[0].cpu).Seconds())

				if p[1].wall < p[0].wall {
					faster++
				}
			}

			fmt.Fprintf(&out, "case=%s workers=%d run=%s pr-main of each pair: wall median %+.2f, cpu median %+.2f, pr wall faster in %d/%d\n",
				cfg.c.name, cfg.workers, kind, median(wallDiffs), median(cpuDiffs), faster, len(pairs))
		}
	}

	for _, c := range cases {
		b.verdicts[c.name].write(&out, c.name)
	}

	b.t.Log(out.String())
}

// write lists the mutants that did not get the same status in every run.
func (v *verdicts) write(out *strings.Builder, name string) {
	keys := make([]string, 0, len(v.mutants))
	for key := range v.mutants {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	differing := 0
	counts := map[string]int{}

	for _, key := range keys {
		byStatus := v.mutants[key]

		seen := 0
		for status, runs := range byStatus {
			seen += len(runs)
			counts[status]++
		}

		if len(byStatus) == 1 && seen == len(v.runs) {
			continue
		}

		differing++

		fmt.Fprintf(out, "case=%s DIFFERS %s (reported in %d of %d runs)\n", name, key, seen, len(v.runs))

		for status, runs := range byStatus {
			fmt.Fprintf(out, "    %s in %d: %s\n", status, len(runs), strings.Join(runs[:min(len(runs), 8)], " "))
		}
	}

	if differing == 0 {
		fmt.Fprintf(out, "case=%s verdicts identical in all %d runs: %d mutants %v\n", name, len(v.runs), len(keys), counts)

		return
	}

	fmt.Fprintf(out, "case=%s verdicts: %d of %d mutants differ over %d runs\n", name, differing, len(keys), len(v.runs))
}

// buildGomu builds the two commits from a full clone, as the checkout of CI is
// shallow.
func (b *bench) buildGomu(tmp string) [2]build {
	clone := filepath.Join(tmp, "gomu")
	b.command(tmp, "git", "clone", "--quiet", gomuRepo, clone)

	builds := [2]build{{name: "main"}, {name: "pr"}}

	for i, commit := range []string{mainCommit, prCommit} {
		b.command(clone, "git", "fetch", "--quiet", "origin", commit)
		b.command(clone, "git", "checkout", "--quiet", "--detach", commit)

		builds[i].path = filepath.Join(tmp, "gomu-"+builds[i].name)
		b.command(clone, "go", "build", "-o", builds[i].path, "./cmd/gomu")
	}

	return builds
}

// cobraCase mutates the lines the checked-out commit of cobra changed.
func (b *bench) cobraCase(tmp string) benchCase {
	dir := filepath.Join(tmp, "cobra")
	b.command(tmp, "git", "clone", "--quiet", cobraRepo, dir)
	b.command(dir, "git", "checkout", "--quiet", "--detach", cobraCommit)

	return benchCase{name: "cobra", dir: dir, args: []string{"--changed-lines", "--base-sha", "HEAD~1"}}
}

// smallCase writes a module with a few mutants and a test that takes no time.
func (b *bench) smallCase(tmp string) benchCase {
	dir := filepath.Join(tmp, "small")
	if err := os.Mkdir(dir, 0o750); err != nil {
		b.t.Fatal(err)
	}

	files := map[string]string{
		"go.mod": "module example.com/m\n\ngo 1.22\n",
		"a.go": `package m

func Add(a, b int) int {
	if b > 100 {
		return a - b
	}
	return a + b
}
`,
		"a_test.go": `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, err := os.Stat("left"); err == nil {
		t.Fatal("a file another run left")
	}
	if Add(1, 2) != 3 {
		os.WriteFile("left", nil, 0o600)
		t.Fatal("wrong")
	}
}
`,
	}

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			b.t.Fatal(err)
		}
	}

	return benchCase{name: "small", dir: dir, args: []string{"--incremental=false"}}
}

// command runs a set-up command and returns its output, failing the test if it
// fails.
func (b *bench) command(dir, name string, args ...string) string {
	b.t.Helper()

	cmd := exec.CommandContext(b.ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = b.env
	cmd.WaitDelay = 5 * time.Second

	out, err := cmd.CombinedOutput()
	if err != nil {
		b.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, tail(out))
	}

	return string(out)
}

// plainEnv is the environment without what CI and go test put there that
// changes what gomu or the go command do.
func plainEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")

		return key == "CI" || key == "GOFLAGS" || key == "GORACE" ||
			strings.HasPrefix(key, "GITHUB_") || strings.HasPrefix(key, "RUNNER_")
	})
}

// waitForOtherPackages blocks until the go command running this test has had
// no other child for a while: go test ./... builds and tests the other packages
// at the same time, which would be measured along with gomu.
func waitForOtherPackages(ctx context.Context, t *testing.T) {
	t.Helper()

	if runtime.GOOS != "linux" {
		t.Log("LINUXBENCH not on linux: not waiting for other packages")

		return
	}

	var (
		quietSince time.Time
		previous   string
	)

	for {
		others := strings.Join(siblings(), " ")
		if others != previous {
			t.Logf("LINUXBENCH after %s the other children of go are [%s]", time.Since(started).Round(time.Second), others)
			previous = others
		}

		switch {
		case others != "":
			quietSince = time.Time{}
		case quietSince.IsZero():
			quietSince = time.Now()
		case time.Since(quietSince) >= quietFor:
			t.Logf("LINUXBENCH quiet after %s, load=%s", time.Since(started).Round(time.Second), loadavg())

			return
		}

		if time.Since(started) >= longestWait {
			t.Logf("LINUXBENCH NOT QUIET after %s, measuring anyway", longestWait)

			return
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

// siblings names the live processes that share the parent of this one, apart
// from the go command's own go children (telemetry).
func siblings() []string {
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return nil
	}

	var names []string

	for _, path := range stats {
		data, err := os.ReadFile(path)
		if err != nil {
			continue // It ended.
		}

		// The line is "pid (comm) state ppid ..."; comm may hold anything.
		line := string(data)
		open, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')

		if open < 0 || end < open {
			continue
		}

		fields := strings.Fields(line[end+1:])
		name := line[open+1 : end]

		if len(fields) < 2 || fields[0] == "Z" || name == "go" ||
			fields[1] != strconv.Itoa(os.Getppid()) || filepath.Base(filepath.Dir(path)) == strconv.Itoa(os.Getpid()) {
			continue
		}

		names = append(names, name)
	}

	slices.Sort(names)

	return names
}

func loadavg() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "unknown"
	}

	fields := strings.Fields(string(data))

	return strings.Join(fields[:min(len(fields), 3)], ",")
}

func median(values []float64) float64 {
	s := slices.Sorted(slices.Values(values))

	return (s[(len(s)-1)/2] + s[len(s)/2]) / 2
}

func spread(values []float64) string {
	return fmt.Sprintf("%.2f/%.2f/%.2f", median(values), slices.Min(values), slices.Max(values))
}

func list(values []float64) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = strconv.FormatFloat(v, 'f', 2, 64)
	}

	return strings.Join(parts, " ")
}

func tail(out []byte) string {
	const keep = 4000

	return string(out[max(0, len(out)-keep):])
}
