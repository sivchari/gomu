package multi

// Total adds up a slice with a helper from the other file.
func Total(xs []int) int {
	t := 0
	for _, x := range xs {
		t += twice(x) - x
	}

	return t
}
