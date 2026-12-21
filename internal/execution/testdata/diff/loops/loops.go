// Package loops has for loops whose post statements are mutated. Each loop
// stops by itself after a few steps, so that no mutant of it runs forever.
package loops

// Count has a post statement that is an increment.
func Count(n int) (sum, steps int) {
	for i := 0; i < n; i++ {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Two has a post statement that assigns two variables.
func Two(n int) (sum, steps int) {
	for i, j := 0, n; i < j; i, j = i+1, j-1 {
		sum += i * j
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Step has a post statement that is a compound assignment.
func Step(n int) (sum, steps int) {
	for i := 0; i < n; i += 2 {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

func bump(p *int) { *p++ }

// Call has a post statement that is a call.
func Call(n int) (sum, steps int) {
	for i := 0; i < n; bump(&i) {
		sum += i
		steps++

		if steps > 20 {
			break
		}
	}

	return sum, steps
}

// Funcs keeps the variable of each iteration in a closure.
func Funcs() []int {
	var fs []func() int

	for i := 0; i < 3; i++ {
		fs = append(fs, func() int { return i })

		if len(fs) > 20 {
			break
		}
	}

	got := make([]int, 0, len(fs))

	for _, f := range fs {
		got = append(got, f())
	}

	return got
}
