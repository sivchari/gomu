// Package calc has operators over many types, none of them constant.
package calc

import "time"

// Celsius is a named float type.
type Celsius float64

// Bits is a named unsigned type.
type Bits uint8

// Size is a constant expression: its operators cannot be switched at run time.
const Size = 4 * 8

// Half is an array length, which must stay constant.
var Half [Size / 2]byte

func Add(a, b int) int { return a + b }

func Div(a, b int) int {
	if b == 0 {
		return 0
	}

	return a / b
}

func Avg(xs []float64) float64 {
	sum := 0.0
	for _, x := range xs {
		sum += x
	}

	if len(xs) == 0 {
		return 0
	}

	return sum / float64(len(xs))
}

func Scale(c, k Celsius) Celsius { return c*k + 32 }

func Timeout(d time.Duration) time.Duration { return d*2 - time.Second }

// Counter counts to n. Its for loop has a post statement, which is built on
// its own; the guard keeps every mutant of the loop finite.
func Counter(n int) int {
	c := 0

	for i := 0; i < n; i++ {
		c++

		if i > 1000 || i < -1000 {
			break
		}
	}

	c += 2
	c -= 1

	return c
}

func Flags(b Bits, shift uint) Bits { return (b << shift) | (b & 0x0f) ^ 1 }

func Neg(x int) int { return -x }

func Clamp(x, lo, hi int) int {
	if x < lo {
		return lo
	}

	if x > hi {
		return hi
	}

	return x
}

func Pair(s string) bool { return s == "a" || s != "b" }

func Same(a, b *int) bool { return a == b }

func Empty(s []int) bool { return s == nil }
