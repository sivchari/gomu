package compilecheck

import (
	"path/filepath"
	"strings"
	"testing"
)

const bodies = `package m

import (
	"strconv"
	s "strings"
)

const limit = 3

var byLimit [limit]int

var _ = byLimit[limit-1]

var zero = 0

var first = start()

func start() int { return zero + 1 }

type list[T any] struct{ items []T }

func (l *list[T]) size() int { return len(l.items) + 0 }

func larger[T int | float64](a, b T) T {
	if a > b {
		return a
	}

	return b
}

func count(n int) (total int) {
outer:
	for i := range n {
		func() { total += i }()

		if total > limit {
			break outer
		}
	}

	return total + count(n-1)
}

func name(n int) string { return strconv.Itoa(n) + s.ToUpper("a") }

func init() { zero = len(byLimit) - 1 }
`

func TestChecker_Check_OneFunctionOrTheWholePackage(t *testing.T) {
	// Ranging over an int needs go1.22.
	dir, checker := loadModule(t, map[string]string{"m.go": bodies, "go.mod": "module example.com/m\n\ngo 1.22\n"})
	path := filepath.Join(dir, "m.go")

	pkg, err := checker.bc.LoadPackage(path)
	if err != nil {
		t.Fatal(err)
	}

	file, ok := pkg.Index(path)
	if !ok {
		t.Fatalf("%s is not in the package", path)
	}

	tests := []struct {
		name     string
		old, new string
		// alone says that the function by itself shows that the file compiles.
		alone bool
		// msg is a substring of the type error of a file that does not compile.
		msg string
	}{
		{name: "method of a generic type", old: "len(l.items) + 0", new: "len(l.items) - 0", alone: true},
		{name: "generic function", old: "a > b", new: "a >= b", alone: true},
		{name: "recursion, closure and label", old: "total > limit", new: "total >= limit", alone: true},
		{name: "init function", old: "len(byLimit) - 1", new: "len(byLimit) + 1", alone: true},
		{name: "predeclared name added", old: "total > limit", new: "true", alone: true},
		{name: "name removed", old: "return total + count(n-1)", new: "return count(n-1)", alone: true},
		{name: "label no longer used", old: "break outer", new: "break", msg: "declared and not used"},
		{name: "reference that closes a cycle", old: "return zero + 1", new: "return first + 1", msg: "initialization cycle"},
		{name: "import no longer used", old: "strconv.Itoa(n)", new: `""`, msg: "imported and not used"},
		{name: "renamed import no longer used", old: `s.ToUpper("a")`, new: `"a"`, msg: "imported as s and not used"},
		{name: "constant used by other declarations", old: "limit = 3", new: "limit = 0", msg: "invalid argument"},
		{name: "change outside any function", old: "var zero = 0", new: `var zero = ""`, msg: "mismatched types"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := []byte(strings.Replace(bodies, tt.old, tt.new, 1))

			if got := checker.bodyCompiles(pkg, file, src); got != tt.alone {
				t.Errorf("bodyCompiles = %v, want %v", got, tt.alone)
			}

			res := checker.Check(path, src)

			switch {
			case tt.msg == "" && res.Verdict != Compiles:
				t.Errorf("Check = %+v, want Compiles", res)
			case tt.msg != "" && (res.Verdict != Fails || !strings.Contains(res.Message, tt.msg)):
				t.Errorf("Check = %+v, want Fails with %q", res, tt.msg)
			}
		})
	}

	// The copy of the package that the function is added to is used again and
	// then replaced, with the same answers.
	src := []byte(strings.Replace(bodies, "a > b", "a >= b", 1))
	for range maxUses + 1 {
		if !checker.bodyCompiles(pkg, file, src) {
			t.Fatal("bodyCompiles = false after many checks")
		}
	}
}
