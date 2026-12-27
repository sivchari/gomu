package gomu

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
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

// importersProject writes a module in which lib is imported by app, directly
// and through mid, and by broken, whose tests fail.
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
		"broken/broken_test.go": "package broken\n\nimport (\n\t\"testing\"\n\n\t\"example.com/imp/lib\"\n)\n\n" +
			"func TestBroken(t *testing.T) {\n\tlib.Half(1)\n\tt.Fatal(\"always\")\n}\n",
	} {
		writeProjectFile(t, root, name, content)
	}

	return root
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

	// Only lib is mutated: app and broken are found in the module.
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
