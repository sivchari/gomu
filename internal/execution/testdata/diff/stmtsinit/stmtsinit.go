// Package stmtsinit has statements in the header of an if, a for or a switch.
package stmtsinit

// Chain runs a statement in the header of each if of a chain.
func Chain(n int) (got, calls int) {
	var a, b int

	note := func() { calls++ }

	if a = n + 1; n == 0 {
		got = a
	} else if b += 2; n == 1 {
		got = a + b
	} else if note(); n == 2 {
		got = 20
	} else {
		got = 30
	}

	return got, calls
}

// Count has a loop whose init sets a variable that lives on after the loop.
func Count(n int) (sum, i int) {
	steps := 0

	outer := 0

outerLoop:
	for i = 1; i < n; i++ {
		for outer = 0; outer < i; outer++ {
			steps++

			if steps > 50 {
				break outerLoop
			}

			if outer == 2 {
				continue outerLoop
			}

			sum += outer
		}
	}

	return sum, i
}

// Pick has a statement in the header of a switch and of a type switch.
func Pick(n int) (got int) {
	var x int

	switch x = n * 2; x {
	case 2:
		got = 1
	case 4:
		got = 2
	}

	var v interface{}

	switch v = x; v.(type) {
	case int:
		got += 10
	}

	switch x++; {
	case x > 3:
		got += 100
	}

	return got
}

// At indexes xs in the header of an if, which panics out of range.
func At(xs []int, i int) (x int) {
	if x = xs[i]; x > 0 {
		return x
	}

	return -1
}

// Sent sends in the header of an if.
func Sent() int {
	c := make(chan int, 1)

	if c <- 1; len(c) > 0 {
		return len(c)
	}

	return 0
}
