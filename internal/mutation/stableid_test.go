package mutation

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

// generateIn writes src as name inside a module rooted at root and returns the
// mutants of the file, found with root as the module root.
func generateIn(t *testing.T, root, name, src string) []Mutant {
	t.Helper()

	path := filepath.Join(root, name)

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	engine, err := New()
	if err != nil {
		t.Fatal(err)
	}

	engine.SetRoot(root)

	mutants, err := engine.GenerateMutants(path)
	if err != nil {
		t.Fatal(err)
	}

	return mutants
}

// idsIn returns the IDs of the mutants of function fn.
func idsIn(mutants []Mutant, fn string) []string {
	var ids []string

	for _, m := range mutants {
		if m.Function == fn {
			ids = append(ids, m.ID)
		}
	}

	slices.Sort(ids)

	return ids
}

var idPattern = regexp.MustCompile(`^[0-9a-f]{13}$`)

// idsOfType returns the IDs of the mutants of type typ in function fn.
func idsOfType(mutants []Mutant, fn, typ string) []string {
	var ids []string

	for _, m := range mutants {
		if m.Function == fn && m.Type == typ {
			ids = append(ids, m.ID)
		}
	}

	return ids
}

const stableBase = `package m

func Add(a, b int) int {
	return a + b
}
`

func TestStableID_IsShortHexAndUnique(t *testing.T) {
	mutants := generateIn(t, t.TempDir(), "add.go", stableBase)
	if len(mutants) == 0 {
		t.Fatal("no mutants")
	}

	seen := make(map[string]bool)

	for _, m := range mutants {
		if !idPattern.MatchString(m.ID) {
			t.Errorf("ID %q must have 13 hex characters", m.ID)
		}

		if seen[m.ID] {
			t.Errorf("ID %q is used twice", m.ID)
		}

		seen[m.ID] = true
	}
}

func TestStableID_SurvivesCodeInsertedAbove(t *testing.T) {
	root := t.TempDir()

	before := idsIn(generateIn(t, root, "add.go", stableBase), "Add")
	if len(before) == 0 {
		t.Fatal("Add has no mutants")
	}

	shifted := "package m\n\n// Sub is new and sits above Add.\nfunc Sub(a, b int) int {\n\treturn a - b\n}\n\n" + stableBase[len("package m\n\n"):]
	after := generateIn(t, root, "add.go", shifted)

	if got := idsIn(after, "Add"); !slices.Equal(got, before) {
		t.Errorf("IDs of Add moved when a function was added above it:\nbefore %v\nafter  %v", before, got)
	}

	if len(idsIn(after, "Sub")) == 0 {
		t.Error("the new function has no mutants")
	}
}

func TestStableID_DoesNotDependOnLinesOrColumns(t *testing.T) {
	root := t.TempDir()

	before := idsIn(generateIn(t, root, "add.go", stableBase), "Add")
	spaced := "package m\n\n\n\n\nfunc Add(a, b int) int {\n\n\t\treturn    a +    b\n}\n"

	if got := idsIn(generateIn(t, root, "add.go", spaced), "Add"); !slices.Equal(got, before) {
		t.Errorf("IDs changed with the layout:\nbefore %v\nafter  %v", before, got)
	}
}

func TestStableID_ChangesWithTheMutation(t *testing.T) {
	root := t.TempDir()

	plus := idsOfType(generateIn(t, root, "op.go", stableBase), "Add", "arithmetic_binary")
	minus := idsOfType(generateIn(t, root, "op.go", "package m\n\nfunc Add(a, b int) int {\n\treturn a - b\n}\n"), "Add", "arithmetic_binary")

	if len(plus) == 0 || len(minus) == 0 {
		t.Fatal("no arithmetic mutants")
	}

	for _, id := range plus {
		if slices.Contains(minus, id) {
			t.Errorf("ID %q is the same for a+b and a-b", id)
		}
	}

	hello := idsOfType(generateIn(t, root, "str.go", "package m\n\nfunc Name() {\n\t_ = \"hello\"\n}\n"), "Name", "string_literal")
	world := idsOfType(generateIn(t, root, "str.go", "package m\n\nfunc Name() {\n\t_ = \"world\"\n}\n"), "Name", "string_literal")

	if len(hello) == 0 || len(world) == 0 {
		t.Fatal("no string literal mutants")
	}

	for _, id := range hello {
		if slices.Contains(world, id) {
			t.Errorf("ID %q is the same for \"hello\" and \"world\"", id)
		}
	}
}

func TestStableID_ChangesWithFileAndFunction(t *testing.T) {
	root := t.TempDir()

	a := generateIn(t, root, "a.go", stableBase)
	b := generateIn(t, root, "sub/b.go", stableBase)

	if slices.Equal(idsIn(a, "Add"), idsIn(b, "Add")) {
		t.Error("the same function in two files has the same IDs")
	}

	renamed := generateIn(t, root, "a.go", "package m\n\nfunc Plus(a, b int) int {\n\treturn a + b\n}\n")
	if slices.Equal(idsIn(a, "Add"), idsIn(renamed, "Plus")) {
		t.Error("two functions of one file have the same IDs")
	}
}

func TestStableID_IdenticalMutantsInOneFunctionDiffer(t *testing.T) {
	src := "package m\n\nfunc Twice(a, b, c, d int) (int, int) {\n\treturn a + b, c + d\n}\n"
	mutants := generateIn(t, t.TempDir(), "twice.go", src)

	seen := make(map[string]Mutant)
	pairs := 0

	for _, m := range mutants {
		if m.Original == "+" && m.Mutated == "-" {
			pairs++
		}

		if prev, dup := seen[m.ID]; dup {
			t.Errorf("%q (%s -> %s) and %q share the ID %s", prev.Description, prev.Original, prev.Mutated, m.Description, m.ID)
		}

		seen[m.ID] = m
	}

	if pairs != 2 {
		t.Fatalf("want two identical + to - mutants, got %d", pairs)
	}
}

func TestStableID_NamesMethodsAndPackageLevelCode(t *testing.T) {
	src := `package m

type T struct{}

func (t *T) Inc(a int) int { return a + 1 }

var Limit = 2 * 3
`
	mutants := generateIn(t, t.TempDir(), "t.go", src)

	var method, global bool

	for _, m := range mutants {
		switch m.Function {
		case "T.Inc":
			method = true
		case "":
			global = true
		}
	}

	if !method {
		t.Error("no mutant is named after the method T.Inc")
	}

	if !global {
		t.Error("no mutant has an empty function for the package level")
	}
}
