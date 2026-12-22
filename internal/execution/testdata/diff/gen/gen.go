package gen

// Number is a numeric type set.
type Number interface{ ~int | ~float64 }

// Sum adds a slice of any number type; the operators work on type parameters.
func Sum[T Number](xs []T) T {
	var s T

	for _, x := range xs {
		s += x
	}

	return s
}

// Pick compares type parameters of a comparable constraint.
func Pick[T comparable](a, b T) bool { return a == b }

// Twice has a concrete body next to the generic ones.
func Twice(x int) int { return x * 2 }
