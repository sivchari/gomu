package gomu

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
	"github.com/sivchari/gomu/internal/shard"
)

// importersApp is the package of the fixture whose tests see what those of lib
// miss.
const importersApp = "example.com/imp/app"

const importersLib = `package lib

const factor = 10

// Half is tested by app only.
func Half(x int) int { return x / 2 }

// Double is run by lib's test, which says too little, and reached by app
// through mid.
func Double(x int) int { return x * 2 }

// Triple is run by app, whose test says nothing of it.
func Triple(x int) int { return x * 3 }

// Unused is run by no test.
func Unused(x int) int { return x + 1 }

// Scale has a constant, which cannot be switched at run time.
func Scale(x int) int { return x * factor }
`

const importersAppTest = `package app_test

import (
	"testing"

	"example.com/imp/lib"
	"example.com/imp/mid"
)

func TestHalf(t *testing.T) {
	if got := lib.Half(8); got != 4 {
		t.Fatal(got)
	}
}

func TestQuad(t *testing.T) {
	if got := mid.Quad(3); got != 12 {
		t.Fatal(got)
	}
}

func TestTriple(t *testing.T) {
	lib.Triple(2)
}

func TestScale(t *testing.T) {
	if got := lib.Scale(3); got != 30 {
		t.Fatal(got)
	}
}
`

const importersCliTest = `package cli_test

import (
	"testing"

	"example.com/imp/lib"
)

func TestCli(t *testing.T) {
	lib.Triple(1)
}
`

// importersProject writes a module in which lib is imported by app, directly
// and through mid, and by cli.
func importersProject(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":          "module example.com/imp\n\ngo 1.22\n",
		"lib/lib.go":      importersLib,
		"lib/lib_test.go": "package lib\n\nimport \"testing\"\n\nfunc TestDouble(t *testing.T) {\n\tif Double(0) != 0 {\n\t\tt.Fatal(\"Double\")\n\t}\n}\n",
		"mid/mid.go":      "package mid\n\nimport \"example.com/imp/lib\"\n\nfunc Quad(x int) int { return lib.Double(lib.Double(x)) }\n",
		"app/app.go":      "package app\n",
		"app/app_test.go": importersAppTest,
		"cli/cli.go":      "package cli\n",
		"cli/cli_test.go": importersCliTest,
	} {
		writeProjectFile(t, root, name, content)
	}

	return root
}

// processes is how many test processes the run started.
func (r reuseRun) processes() (n int) {
	for _, phase := range r.engine.executor.Stats().Phases {
		n += phase.Processes
	}

	return n
}

// requireAsked checks of which importers the run ran the tests.
func requireAsked(t *testing.T, run reuseRun, app, cli bool) {
	t.Helper()

	for importer, want := range map[string]bool{importersApp: app, "example.com/imp/cli": cli} {
		if got := strings.Contains(run.output, "Running the tests of "+importer+" "); got != want {
			t.Errorf("asked %s: %v, want %v\n%s", importer, got, want, run.output)
		}
	}
}

// TestRun_ImportersReused checks that what an importer answered is taken over
// while the importer and all it is built from are as they were.
func TestRun_ImportersReused(t *testing.T) {
	project := importersProject(t)

	first := runProject(t, project, &RunOptions{})
	requireOK(t, first)
	requireImporterVerdicts(t, first)
	requireAsked(t, first, true, true)

	again := runProject(t, project, &RunOptions{})
	requireOK(t, again)
	requireImporterVerdicts(t, again)
	requireImporterSurvivors(t, project)
	requireAsked(t, again, false, false)

	if n, mutants, builds := again.processes(), again.executed(), again.engine.executor.Stats().Builds; n+mutants+builds != 0 {
		t.Errorf("a run with nothing changed started %d test processes, %d mutants and %d builds\n%s", n, mutants, builds, again.output)
	}

	writeProjectFile(t, project, "app/app_test.go", importersAppTest+"\nfunc TestMore(t *testing.T) {}\n")

	app := runProject(t, project, &RunOptions{})
	requireOK(t, app)
	requireImporterVerdicts(t, app)
	requireAsked(t, app, true, false)

	writeProjectFile(t, project, "cli/cli_test.go", importersCliTest+"\nfunc TestMore(t *testing.T) {}\n")

	cli := runProject(t, project, &RunOptions{})
	requireOK(t, cli)
	requireImporterVerdicts(t, cli)
	requireAsked(t, cli, false, true)

	fresh := runProject(t, project, &RunOptions{Fresh: true})
	requireOK(t, fresh)
	requireImporterVerdicts(t, fresh)
	requireAsked(t, fresh, true, true)
}

// TestRun_ImportersReadsChanged checks that the tests of an importer whose
// answers are taken over run again once something they read has changed, and
// that the answers do not count while they fail.
func TestRun_ImportersReadsChanged(t *testing.T) {
	project := importersProject(t)
	marker := filepath.Join(t.TempDir(), "app")

	// Neither source nor test data, so no hash covers it. The marker goes
	// through syscall, which unlike os does not log it.
	writeProjectFile(t, project, "app/fixtures/want", "ok")
	writeProjectFile(t, project, "app/fixture_test.go", `package app_test

import (
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestFixture(t *testing.T) {
	if fd, err := syscall.Open(`+strconv.Quote(marker)+`, syscall.O_CREAT|syscall.O_WRONLY, 0o600); err == nil {
		syscall.Close(fd)
	}

	if got, err := os.ReadFile("fixtures/want"); err != nil || !strings.HasPrefix(string(got), "ok") {
		t.Fatal("fixture")
	}
}
`)

	run := func(name string, ran, asked bool) reuseRun {
		t.Helper()

		r := runProject(t, project, &RunOptions{})
		requireOK(t, r)

		if got := slowRan(t, marker); got != ran {
			t.Errorf("%s: the tests of app ran = %v, want %v\n%s", name, got, ran, r.output)
		}

		if got := strings.Contains(r.output, "Running the tests of "+importersApp+" "); got != asked {
			t.Errorf("%s: app was asked = %v, want %v\n%s", name, got, asked, r.output)
		}

		return r
	}

	requireImporterVerdicts(t, run("first run", true, true))
	requireImporterVerdicts(t, run("nothing changed", false, false))

	writeProjectFile(t, project, "app/fixtures/want", "ok, still")
	requireImporterVerdicts(t, run("the fixture changed", true, false))
	requireImporterVerdicts(t, run("nothing changed since", false, false))

	writeProjectFile(t, project, "app/fixtures/want", "broken")

	broken := run("the fixture breaks the test", true, false)

	for _, res := range viable(t, broken, "Half") {
		if res.Status != mutation.StatusNotCovered || res.KilledIn != "" {
			t.Errorf("Half %s with app failing: %s in %q, want NOT_COVERED", res.Mutant.Description, res.Status, res.KilledIn)
		}
	}

	if len(broken.summary.PackageFailures) != 0 {
		t.Errorf("the failing importer counts as a failure of the run: %+v", broken.summary.PackageFailures)
	}

	writeProjectFile(t, project, "app/fixtures/want", "ok")
	requireImporterVerdicts(t, run("the fixture is back", true, true))
	requireImporterVerdicts(t, run("nothing changed at last", false, false))
}

// viable returns the results of the mutants of function that compile.
func viable(t *testing.T, run reuseRun, function string) []mutation.Result {
	t.Helper()

	var out []mutation.Result

	for _, res := range run.summary.Results {
		if res.Mutant.Function == function && res.Status != mutation.StatusNotViable {
			out = append(out, res)
		}
	}

	if len(out) == 0 {
		t.Fatalf("no mutant of %q\n%s", function, run.output)
	}

	return out
}

func requireImporterVerdicts(t *testing.T, run reuseRun) {
	t.Helper()

	for _, res := range viable(t, run, "Half") {
		if res.Status != mutation.StatusKilled || res.KilledIn != importersApp || res.KilledBy != "TestHalf" {
			t.Errorf("Half %s: %s by %q in %q", res.Mutant.Description, res.Status, res.KilledBy, res.KilledIn)
		}
	}

	transitive := 0

	for _, res := range viable(t, run, "Double") {
		if res.Status != mutation.StatusKilled {
			t.Errorf("Double %s: %s", res.Mutant.Description, res.Status)
		}

		if res.KilledIn == importersApp {
			transitive++
		}
	}

	if transitive == 0 {
		t.Errorf("app killed no mutant of Double through mid\n%s", run.output)
	}

	for _, res := range viable(t, run, "Triple") {
		if res.Status != mutation.StatusSurvived || !slices.Contains(res.CoveredBy, importersApp+".TestTriple") {
			t.Errorf("Triple %s: %s, covered by %q", res.Mutant.Description, res.Status, res.CoveredBy)
		}
	}

	for _, res := range viable(t, run, "Unused") {
		if res.Status != mutation.StatusNotCovered {
			t.Errorf("Unused %s: %s", res.Mutant.Description, res.Status)
		}
	}

	constant := false

	for _, res := range run.summary.Results {
		if res.Mutant.Original == "10" && res.KilledIn == importersApp {
			constant = true
		}
	}

	if !constant {
		t.Errorf("app killed no mutant of the constant\n%s", run.output)
	}
}

// requireImporterSurvivors checks that "gomu survivors" agrees with the run: it
// does not list what the importers killed.
func requireImporterSurvivors(t *testing.T, project string) {
	t.Helper()

	var out bytes.Buffer
	if err := Survivors(&out, project+"/...", &SurvivorsOptions{Format: FormatJSON}); err != nil {
		t.Fatal(err)
	}

	var survivors []Survivor
	if err := json.Unmarshal(out.Bytes(), &survivors); err != nil {
		t.Fatal(err)
	}

	listed := map[string]bool{}

	for _, s := range survivors {
		listed[s.Function] = true

		if s.Function == "Triple" &&
			(s.Status != string(mutation.StatusSurvived) || !slices.Contains(s.CoveredBy, importersApp+".TestTriple")) {
			t.Errorf("survivors lists Triple as %s, covered by %q", s.Status, s.CoveredBy)
		}
	}

	if listed["Half"] || listed["Double"] || !listed["Triple"] || !listed["Unused"] {
		t.Errorf("survivors lists the functions %v, want Triple and Unused and neither Half nor Double", listed)
	}
}

// TestRun_Importers checks that the tests of the packages that import a mutated
// one judge what its own tests miss, wherever the run is pointed at, and that a
// package whose tests do not pass takes no part.
func TestRun_Importers(t *testing.T) {
	project := importersProject(t)
	writeProjectFile(t, project, "broken/broken_test.go",
		"package broken\n\nimport (\n\t\"testing\"\n\n\t\"example.com/imp/lib\"\n)\n\n"+
			"func TestBroken(t *testing.T) {\n\tlib.Half(1)\n\tt.Fatal(\"always\")\n}\n")

	// Only lib is mutated: app, cli and broken are found in the module.
	var warnings bytes.Buffer

	first := runProjectContext(t.Context(), t, project+"/lib", &RunOptions{}, func(e *Engine) {
		e.executor.SetWarnWriter(&warnings)
	})
	requireOK(t, first)
	requireImporterVerdicts(t, first)

	if len(first.summary.PackageFailures) != 0 {
		t.Errorf("the failing importer counts as a failure of the run: %+v", first.summary.PackageFailures)
	}

	if !strings.Contains(warnings.String(), "example.com/imp/broken do not pass") {
		t.Errorf("the run does not say that broken takes no part:\n%s", warnings.String())
	}

	requireImporterSurvivors(t, project)

	// The lines of a run of selected mutants name the package that killed one.
	halves := viable(t, first, "Half")
	half := make([]string, 0, len(halves))

	for _, res := range halves {
		half = append(half, res.Mutant.ID)
	}

	only, err := runOnly(t, project+"/lib", half...)
	if want := "KILLED by TestHalf in " + importersApp; err != nil || !strings.Contains(only, want) {
		t.Errorf("--only: %v, want a line with %q\n%s", err, want, only)
	}

	// What was stored is the verdict of lib's own tests, so the importers judge
	// a reused survivor as they judge a new one.
	second := runProject(t, project+"/lib", &RunOptions{})
	requireOK(t, second)
	requireImporterVerdicts(t, second)

	writeProjectFile(t, project, "app/app_test.go", strings.Replace(importersAppTest, "got != 4", "got < 0", 1))

	third := runProject(t, project+"/lib", &RunOptions{})
	requireOK(t, third)

	survived := 0

	for _, res := range viable(t, third, "Half") {
		if res.Status == mutation.StatusSurvived {
			survived++
		}
	}

	if survived == 0 {
		t.Errorf("a weaker test of app left every mutant of Half killed\n%s", third.output)
	}
}

// TestMerge_ImporterCodeDiffers checks that parts whose code differs only in a
// package that imports a mutated one, and has no mutant, are not merged.
func TestMerge_ImporterCodeDiffers(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	quietCI(t)
	shardProject(t)

	const use = "package use_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/split/small\"\n)\n\n" +
		"func TestUse(t *testing.T) { small.Double(1) }\n"

	writeProjectFile(t, ".", "use/use.go", "package use\n")
	writeProjectFile(t, ".", "use/use_test.go", use)

	reports := t.TempDir()
	part := func(i int) {
		opts := shardOptions(i, 2)
		opts.Fresh = true

		if out, err := runShard(t, opts); err != nil {
			t.Fatalf("part %d: %v\n%s", i, err, out)
		}

		copyFile(t, shard.ReportName, filepath.Join(reports, strconv.Itoa(i), shard.ReportName))
	}

	part(1)
	writeProjectFile(t, ".", "use/use_test.go", use+"\nfunc TestMore(t *testing.T) {}\n")
	part(2)

	if out, err := mergeParts(t, reports, &MergeOptions{}); err == nil || !strings.Contains(err.Error(), "differ") {
		t.Errorf("merge of parts run on different tests of use: %v\n%s", err, out)
	}

	// The same code merges.
	part(1)

	if out, err := mergeParts(t, reports, &MergeOptions{}); err != nil {
		t.Errorf("merge of parts run on the same code: %v\n%s", err, out)
	}
}
