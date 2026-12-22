package gen

import "testing"

func TestGen(t *testing.T) {
	if Sum([]int{1, 2, 3}) != 6 || Sum([]float64{0.5, 0.25}) != 0.75 {
		t.Fatal("Sum")
	}

	if !Pick("a", "a") || Pick(1, 2) {
		t.Fatal("Pick")
	}

	if Twice(4) != 8 {
		t.Fatal("Twice")
	}
}
