// Package stmts has the statements and literals that are removed or replaced
// at run time: blocks, statements, case clauses, strings and numbers.
package stmts

import (
	"fmt"
	"runtime"
	"time"
)

// Level is a named integer type.
type Level int

// Name is a named string type.
type Name string

// Log records what the functions do, for the tests to look at.
var Log []string

func note(s string) { Log = append(Log, s) }

// Proc has a body without a result: a function body is left by a return.
func Proc(n int) {
	note("proc")
	note(fmt.Sprint(n))
}

// Loops has loop bodies that are left by a continue.
func Loops(xs []int) int {
	sum := 0

	for _, x := range xs {
		sum += x
		note("range")
	}

	for i := 0; i < 2; i++ {
		note("for")
		sum++
	}

	return sum
}

// Branches has blocks that are wrapped.
func Branches(c bool) {
	if c {
		note("then")
	} else {
		note("else")
	}

	{
		note("bare")
	}

	func() {
		note("lit")
	}()
}

// Stmts has statements of every kind that is removed.
func Stmts(ch chan int) int {
	n := 1
	n++
	n += 2
	n = n * 3
	note("expr")

	defer note("deferred")

	ch <- n

	return n
}

// Sw has case clauses, one of which falls through.
func Sw(n int) (r int) {
	switch n {
	case 1:
		r = 10

		fallthrough
	case 2:
		r += 1
	case 3:
		r = 30
	default:
		r = -1
	}

	return r
}

// Kind switches on a type.
func Kind(v any) string {
	s := "none"

	switch x := v.(type) {
	case int:
		s = fmt.Sprint("int", x)
	case string:
		s = "string"
	}

	return s
}

// Term ends in a switch that is a terminating statement.
func Term(n int) int {
	switch {
	case n > 0:
		return 1
	default:
		return 2
	}
}

// TermIf ends in an if statement that is a terminating statement.
func TermIf(n int) int {
	if n > 0 {
		return 1
	} else {
		return 2
	}
}

// Pan ends in a panic.
func Pan(n int) int {
	if n > 0 {
		return n
	}

	panic("negative")
}

// Dead has a terminating statement that no statement reaches.
func Dead() int {
	return 1
	panic("dead")
}

// Lits returns literals of several types.
func Lits() (string, int, bool, bool, float64, Level, Name) {
	return "x", 5, true, false, 1.5, 3, "n"
}

// Iface returns numbers as interface values, where a float must stay one.
func Iface() (any, any) {
	return 2.5, 3
}

// Local has literals in expressions, some of them constant.
func Local(i int) (string, int, time.Duration, Level) {
	s := "abc"
	n := 10
	d := 5 * time.Second
	l := Level(2)

	var f float64 = 2

	g := f * 3

	_ = g

	if i > 2 {
		n = 1_000
	}

	return s + "!", n + 1, d, l
}

// K is a constant.
const K = 3

var arr [4]int

// T has a struct tag.
type T struct {
	A int `json:"a"`
}

// Const has literals that must stay constants.
func Const(i int) int {
	switch i {
	case 1:
		return 5
	}

	m := map[int]string{4: "four"}
	a := [...]string{2: "two"}

	return arr[2] + K + len(m[4]) + len(a[2])
}

// Where is on line 199 of this file; a mutant that moved the lines would
// change what Multi returns.
func Where() int {
	_, _, line, _ := runtime.Caller(0)

	return line
}

// Multi calls Where after statements that a mutant removes.
func Multi(a, b int) int {
	n := a +
		b

	n++
	note("multi")

	return n + Where()
}

func probe(n int) int {
	note("probe")

	return n
}

// Head has a switch whose init statement and tag are evaluated even when its
// body is removed, and case expressions that are not.
func Head(n int) int {
	r := 0

	switch x := probe(n); probe(x + 1) {
	case probe(4):
		r = 1
	case probe(5):
		r = 2
	}

	return r
}

// Named has a switch that a labeled break leaves, which stays as it is.
func Named(n int) int {
	r := 0

outer:
	switch n {
	case 1:
		for i := 0; i < 5; i++ {
			r++

			if i == 2 {
				break outer
			}
		}

		r += 100
	}

	return r
}
