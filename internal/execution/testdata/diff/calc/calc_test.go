package calc

import (
	"testing"
	"time"
)

func TestArithmetic(t *testing.T) {
	if Add(2, 3) != 5 || Div(9, 3) != 3 || Div(1, 0) != 0 {
		t.Fatal("basic arithmetic")
	}

	if Avg([]float64{1, 2, 3}) != 2 {
		t.Fatal("Avg")
	}

	if Scale(2, 3) != 38 {
		t.Fatal("Scale")
	}

	if Timeout(3*time.Second) != 5*time.Second {
		t.Fatal("Timeout")
	}
}

func TestCounter(t *testing.T) {
	// One loop of five: the bounds and the increment are covered, the
	// compound assignments only partly.
	if Counter(5) != 6 {
		t.Fatalf("Counter(5) = %d", Counter(5))
	}
}

func TestBits(t *testing.T) {
	if Flags(3, 2) != 12|3^1 {
		t.Fatalf("Flags = %d", Flags(3, 2))
	}

	if Neg(3) != -3 {
		t.Fatal("Neg")
	}
}

func TestCompare(t *testing.T) {
	if Clamp(5, 0, 3) != 3 || Clamp(-1, 0, 3) != 0 || Clamp(2, 0, 3) != 2 {
		t.Fatal("Clamp")
	}

	if !Pair("a") || !Pair("c") {
		t.Fatal("Pair")
	}

	x, y := 1, 1
	if !Same(&x, &x) || Same(&x, &y) {
		t.Fatal("Same")
	}

	if !Empty(nil) || Empty([]int{1}) {
		t.Fatal("Empty")
	}
}
