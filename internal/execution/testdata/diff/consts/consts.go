// Package consts has constant expressions, which are switched
// at run time in place, and the constants that must stay constants.
package consts

import (
	"strconv"
	"time"
)

// Bits is a named unsigned type.
type Bits uint8

// Expr has case values that are constant expressions.
func Expr(i int) int {
	switch i {
	case 2 * 3:
		return 1
	case -1:
		return 2
	}

	return 0
}

// Float prints a float32 with all of its digits.
func Float(f float32) string {
	return strconv.FormatFloat(float64(f), 'g', -1, 32)
}

// Timeout is made of constant expressions that take the type of their context.
func Timeout(n int) (time.Duration, float64, Bits, int) {
	var d time.Duration = 5 * time.Second

	var half float64 = 1 / 2

	var b Bits = 1<<2 | 1

	return d, half, b, n + (2 * 3)
}

// K is a constant, which must stay one.
const K = 2 * 3

// Arr has an array length that must stay constant.
var Arr [K + 1]int

// Shift has a constant shift count.
func Shift(x int) int {
	return x << (1 + 2)
}

// Half shifts by a literal count, which is converted to uint.
func Half(x int, n uint8) int {
	return x>>1 + int(n>>1)
}
