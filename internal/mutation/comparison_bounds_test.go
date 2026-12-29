package mutation

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"strings"
	"testing"
)

func TestComparisonBounds_ImpossibleOrders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		params string
		expr   string
		want   []int
	}{
		{"xs []int", "len(xs) < 0", []int{-1}},
		{"xs []int", "0 < cap(xs)", []int{1}},
		{"xs []int", "(len(xs)) < 0", []int{-1}},
		{"xs []int", "len(xs) < 1", nil},
		{"xs []int, len func([]int) int", "len(xs) < 0", nil},
		{"x uint", "x < 0", []int{-1}},
		{"x octet", "x > 255", []int{1}},
		{"x uint16", "x > 65535", []int{1}},
		{"x uint32", "x > 4294967295", []int{1}},
		{"x uint64", "x > 18446744073709551615", []int{1}},
		{"x int8", "x < -128", []int{-1}},
		{"x int8", "x > 127", []int{1}},
		{"x int16", "x < -32768", []int{-1}},
		{"x int32", "x > 2147483647", []int{1}},
		{"x int64", "x < -9223372036854775808", []int{-1}},
		{"x int8", "x > 126", nil},
		{"x int8", "x > -1", nil},
		{"x string", `x < ""`, []int{-1}},
		{"x string", `"" < x`, []int{1}},
		{"x string", `x < "a"`, nil},
		{"x any", `x == ""`, nil},
		{"x float64", "x < 0", nil},
		{"x, y uint8", "x < y", nil},
		{"", "0 < 1", nil},
	}

	var src strings.Builder
	src.WriteString("package p\ntype octet uint8\n")

	for i, tt := range tests {
		fmt.Fprintf(&src, "func f%d(%s) bool { return %s }\n", i, tt.params, tt.expr)
	}

	fset := token.NewFileSet()

	file, err := parser.ParseFile(fset, "bounds.go", src.String(), 0)
	if err != nil {
		t.Fatal(err)
	}

	info := &types.Info{Types: make(map[ast.Expr]types.TypeAndValue), Uses: make(map[*ast.Ident]types.Object)}
	config := &types.Config{}

	if _, err := config.Check("p", fset, []*ast.File{file}, info); err != nil {
		t.Fatal(err)
	}

	bounds := comparisonBounds{info: info}

	var got [][]int

	ast.Inspect(file, func(node ast.Node) bool {
		if stmt, ok := node.(*ast.ReturnStmt); ok {
			got = append(got, bounds.impossibleOrders(stmt.Results[0]))

			return false
		}

		return true
	})

	if len(got) != len(tests) {
		t.Fatalf("checked %d comparisons, want %d", len(got), len(tests))
	}

	for i, tt := range tests {
		if !slices.Equal(got[i], tt.want) {
			t.Errorf("(%s) %s: impossible orders = %v, want %v", tt.params, tt.expr, got[i], tt.want)
		}
	}
}
