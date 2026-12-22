// Package logic has short-circuit operators, operands with side effects,
// loops and error returns.
package logic

import (
	"errors"
	"strconv"
)

var errEmpty = errors.New("empty")

// Node is a list node.
type Node struct {
	next *Node
	val  int
}

// Value guards the dereference with a nil check: && must short-circuit.
func (n *Node) Value() int {
	if n != nil && n.val > 0 {
		return n.val
	}

	return -1
}

func Both(a, b bool) bool { return a && b }

func Either(a, b bool) bool { return a || b }

func Not(a bool) bool { return !a }

var calls int

func side() bool {
	calls++

	return true
}

// Guard counts how often side runs: every operand is evaluated once.
func Guard(ok bool) int {
	calls = 0
	if ok && side() {
		return calls
	}

	return -calls
}

func FirstNeg(xs []int) int {
	for i, x := range xs {
		if x < 0 {
			return i
		}
	}

	return -1
}

func SumUntil(xs []int, stop int) int {
	total := 0

	for _, x := range xs {
		if x == stop {
			break
		}

		if x < 0 {
			continue
		}

		total += x
	}

	return total
}

// Grow bounds its loop twice, so no mutant of it runs forever.
func Grow(n int) int {
	i := 0

	for k := 0; k < 100 && i < n; k++ {
		i += 2

		if k > 1000 {
			break
		}
	}

	return i
}

func Parse(s string) (int, error) {
	if s == "" {
		return 0, errEmpty
	}

	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, err
	}

	return n, nil
}
