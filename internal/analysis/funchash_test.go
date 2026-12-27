package analysis

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const hashSource = `package p

import (
	"fmt"
	_ "embed"
)

type T struct {
	A int ` + "`json:\"a\"`" + `
}

const k = 3

var v = f(2)

func init() { v++ }

// F is documented.
func F(x int) int {
	// a comment
	return x + k
}

func (t *T) M() int { return t.A }

//go:noinline
func G() string { return fmt.Sprint(v) }
`

func summary(t *testing.T, src string) *fileSummary {
	t.Helper()

	s, err := summarize("p.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// edit returns hashSource with the first old replaced by repl.
func edit(t *testing.T, old, repl string) string {
	t.Helper()

	if !strings.Contains(hashSource, old) {
		t.Fatalf("no %q in the source", old)
	}

	return strings.Replace(hashSource, old, repl, 1)
}

func TestSummarize_KeysFunctionsAndMethods(t *testing.T) {
	s := summary(t, hashSource)

	got := slices.Sorted(maps.Keys(s.funcs))
	if want := []string{"F", "G", "T.M"}; !slices.Equal(got, want) {
		t.Errorf("keyed functions = %v, want %v (init is global)", got, want)
	}
}

func TestSummarize_IgnoresCommentsAndLayout(t *testing.T) {
	base := summary(t, hashSource)

	for name, src := range map[string]string{
		"comment in a body":   edit(t, "// a comment\n", ""),
		"doc comment":         edit(t, "// F is documented.\n", "// F is documented\n// at length.\n"),
		"trailing comment":    edit(t, "return x + k", "return x + k // sum"),
		"block comment":       edit(t, "const k = 3", "/* three */ const k = 3"),
		"spacing":             edit(t, "return x + k", "return   x+k"),
		"blank lines":         edit(t, "//go:noinline\n", "\n\n//go:noinline\n"),
		"statement on a line": edit(t, "func (t *T) M() int { return t.A }", "func (t *T) M() int {\n\treturn t.A\n}"),
	} {
		got := summary(t, src)

		if got.global != base.global {
			t.Errorf("%s changed the global part", name)
		}

		if !maps.EqualFunc(got.funcs, base.funcs, slices.Equal) {
			t.Errorf("%s changed a function: %v, was %v", name, got.funcs, base.funcs)
		}
	}
}

// go test compares what an example prints with its output comment, which is
// therefore code of the example.
func TestSummarize_TheOutputCommentOfAnExampleIsPartOfIt(t *testing.T) {
	src := func(comment string) string {
		return "package p\n\nimport \"fmt\"\n\nfunc ExampleF() {\n\tfmt.Println(1)\n\t" + comment + "\n}\n"
	}
	base := summary(t, src("// Output: 1"))

	for name, comment := range map[string]string{
		"another output":  "// Output: 2",
		"unordered":       "// Unordered output: 1",
		"on more lines":   "// Output:\n\t// 2",
		"no output":       "",
		"a remark after":  "// Output: 1\n\n\t// only the last comment counts",
		"a block comment": "/* Output: 2 */",
	} {
		if got := summary(t, src(comment)); slices.Equal(got.funcs["ExampleF"], base.funcs["ExampleF"]) {
			t.Errorf("%s did not change the example", name)
		}
	}

	if got := summary(t, src("// Output:   1")); !slices.Equal(got.funcs["ExampleF"], base.funcs["ExampleF"]) {
		t.Error("spaces around the output changed the example")
	}
}

func TestSummarize_AFunctionChangeIsThatFunctions(t *testing.T) {
	base := summary(t, hashSource)

	got := summary(t, edit(t, "return x + k", "return k + x"))

	if got.global != base.global {
		t.Error("a function body changed the global part")
	}

	for _, key := range []string{"F", "G", "T.M"} {
		same := slices.Equal(got.funcs[key], base.funcs[key])
		if (key == "F") == same {
			t.Errorf("%s: unchanged = %v after editing F only", key, same)
		}
	}
}

func TestSummarize_NewFunctionTouchesNothingElse(t *testing.T) {
	base := summary(t, hashSource)

	got := summary(t, hashSource+"\nfunc Spare() {}\n")

	if got.global != base.global {
		t.Error("an added function changed the global part")
	}

	for key := range base.funcs {
		if !slices.Equal(got.funcs[key], base.funcs[key]) {
			t.Errorf("%s changed when Spare was added", key)
		}
	}

	if len(got.funcs["Spare"]) != 1 {
		t.Error("Spare has no hash")
	}
}

func TestSummarize_GlobalPartsAreGlobal(t *testing.T) {
	base := summary(t, hashSource)

	for name, src := range map[string]string{
		"struct tag":           edit(t, "json:\"a\"", "json:\"b\""),
		"constant":             edit(t, "const k = 3", "const k = 4"),
		"variable initializer": edit(t, "var v = f(2)", "var v = f(3)"),
		"init function":        edit(t, "v++", "v--"),
		"a method":             hashSource + "\nfunc (t *T) N() {}\n",
		"a method removed":     edit(t, "func (t *T) M() int { return t.A }", ""),
		"receiver kind":        edit(t, "func (t *T) M()", "func (t T) M()"),
		"directive":            edit(t, "var v = f(2)", "//go:embed x.txt\nvar v = f(2)"),
		"blank import":         edit(t, `_ "embed"`, `_ "embed"`+"\n\t_ \"time/tzdata\""),
	} {
		if got := summary(t, src); got.global == base.global {
			t.Errorf("%s did not change the global part", name)
		}
	}
}

func TestSummarize_AFileOfFunctionsHasNothingGlobal(t *testing.T) {
	s := summary(t, "package p\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n")

	if s.global != "" || len(s.funcs["TestA"]) != 1 {
		t.Errorf("global = %q, funcs = %v", s.global, s.funcs)
	}
}

func TestSummarize_ADirectiveOfAFunctionIsThatFunctions(t *testing.T) {
	base := summary(t, hashSource)

	got := summary(t, edit(t, "//go:noinline\n", ""))

	if got.global != base.global {
		t.Error("a function's directive changed the global part")
	}

	if slices.Equal(got.funcs["G"], base.funcs["G"]) {
		t.Error("removing //go:noinline did not change G")
	}
}

func TestSummarize_AnImportIsPartOfTheFunctionsOfItsFile(t *testing.T) {
	base := summary(t, hashSource)

	got := summary(t, edit(t, `"fmt"`, `"fmt"`+"\n\t\"strings\""))

	if got.global != base.global {
		t.Error("an import changed the global part")
	}

	for key := range base.funcs {
		if slices.Equal(got.funcs[key], base.funcs[key]) {
			t.Errorf("%s did not change although the file imports another package", key)
		}
	}
}

func TestSummarize_RejectsSourceThatDoesNotParse(t *testing.T) {
	if _, err := summarize("p.go", []byte("package p\nfunc (")); err == nil {
		t.Error("source with a syntax error was hashed")
	}
}

func TestFuncKey(t *testing.T) {
	src := `package p_test

type S[T any] struct{}

func (s *S[T]) Push() {}

func (S[T]) Len() int { return 0 }

func Free() {}

func init() {}

func _() {}

func asm()

//go:nosplit
func Nosplit() {}
`

	f, err := parser.ParseFile(token.NewFileSet(), "x_test.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}

	got := make([]string, 0, len(f.Decls))

	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok {
			continue
		}

		key, keyed := FuncKey(f, fn)
		if !keyed {
			key = "-" + fn.Name.Name
		}

		got = append(got, key)
	}

	want := []string{"xtest:S.Push", "xtest:S.Len", "xtest:Free", "-init", "-_", "-asm", "-Nosplit"}
	if !slices.Equal(got, want) {
		t.Errorf("keys = %v, want %v", got, want)
	}
}

func appInputs(t *testing.T, root string) *PackageInputs {
	t.Helper()

	h, err := NewInputHasher(root, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	in, err := h.Inputs(filepath.Join(root, "app"))
	if err != nil {
		t.Fatal(err)
	}

	return in
}

func TestInputHasher_InputsSplitAPackageIntoFunctions(t *testing.T) {
	root := hashModule(t)
	before := appInputs(t, root)

	for _, key := range []string{"Sum", "TestSum", "xtest:TestExternal"} {
		if before.Funcs[key] == "" {
			t.Errorf("no hash for %s: %v", key, before.Funcs)
		}
	}

	if len(before.TestFiles) != 2 || !filepath.IsAbs(before.TestFiles[0]) {
		t.Errorf("TestFiles = %v, want the two test files with absolute paths", before.TestFiles)
	}

	t.Run("an added function", func(t *testing.T) {
		root := hashModule(t)
		writeModuleFile(t, filepath.Join(root, "app/app.go"), "package app\n\nimport \"example.com/m/lib\"\n\nfunc Sum(a, b int) int { return lib.Add(a, b) }\n\nfunc Spare() {}\n")

		after := appInputs(t, root)

		if after.Global != before.Global || after.Tests != before.Tests {
			t.Error("an added function changed the global part or the tests")
		}

		if after.Whole == before.Whole {
			t.Error("an added function left the whole hash alone")
		}

		if after.Funcs["Sum"] != before.Funcs["Sum"] || after.Funcs["Spare"] == "" {
			t.Errorf("functions: %v", after.Funcs)
		}
	})

	t.Run("a comment", func(t *testing.T) {
		root := hashModule(t)
		writeModuleFile(t, filepath.Join(root, "app/app.go"), "package app\n\nimport \"example.com/m/lib\"\n\n// Sum adds.\nfunc Sum(a, b int) int {\n\t// delegate\n\treturn lib.Add(a, b)\n}\n")

		after := appInputs(t, root)
		if after.Whole != before.Whole {
			t.Errorf("a comment changed the hash: global %v, funcs %v vs %v", after.Global == before.Global, after.Funcs, before.Funcs)
		}
	})

	t.Run("a test", func(t *testing.T) {
		root := hashModule(t)
		writeModuleFile(t, filepath.Join(root, "app/app_test.go"), "package app\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) { _ = Sum(1, 2) }\n\nfunc TestMore(t *testing.T) {}\n")

		after := appInputs(t, root)

		if after.Tests == before.Tests {
			t.Error("a new test left the tests hash alone")
		}

		if after.Global != before.Global || after.Funcs["Sum"] != before.Funcs["Sum"] || after.Funcs["TestSum"] != before.Funcs["TestSum"] {
			t.Error("a new test changed more than the tests")
		}
	})

	t.Run("a change in a dependency", func(t *testing.T) {
		root := hashModule(t)
		writeModuleFile(t, filepath.Join(root, "lib/lib.go"), "package lib\n\nfunc Add(a, b int) int { return b + a }\n")

		if after := appInputs(t, root); after.Global == before.Global {
			t.Error("a change in a dependency left the global part alone")
		}
	})

	t.Run("a test of a dependency", func(t *testing.T) {
		root := hashModule(t)
		writeModuleFile(t, filepath.Join(root, "lib/lib_test.go"), "package lib\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { _ = Add(2, 2) }\n")

		if after := appInputs(t, root); after.Whole != before.Whole {
			t.Error("the tests of a package the package imports are not built into it")
		}
	})
}
