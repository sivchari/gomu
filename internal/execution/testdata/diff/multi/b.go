package multi

func twice(x int) int { return x * 2 }

// Rank is multi-line on purpose: the lines after it must stay where they are.
func Rank(a, b int) int {
	return a +
		b*
			2
}

// Where reports the line the call happens on.
func Where() int {
	return line()
}
