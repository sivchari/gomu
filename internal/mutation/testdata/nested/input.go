package nested

func Chain(a, b, c bool) bool {
	return a && b && c
}

func Sum(a, b, c int) int {
	return a + b + c
}

func Pair() (string, string) {
	return "x", "x"
}
