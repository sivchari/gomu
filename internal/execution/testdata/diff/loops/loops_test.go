package loops

import (
	"slices"
	"testing"
)

func TestCount(t *testing.T) {
	if sum, steps := Count(4); sum != 6 || steps != 4 {
		t.Errorf("Count = %d, %d", sum, steps)
	}
}

func TestTwo(t *testing.T) {
	if sum, steps := Two(5); sum != 10 || steps != 3 {
		t.Errorf("Two = %d, %d", sum, steps)
	}
}

func TestStep(t *testing.T) {
	if sum, steps := Step(7); sum != 12 || steps != 4 {
		t.Errorf("Step = %d, %d", sum, steps)
	}
}

func TestCall(t *testing.T) {
	if sum, steps := Call(3); sum != 3 || steps != 3 {
		t.Errorf("Call = %d, %d", sum, steps)
	}
}

func TestFuncs(t *testing.T) {
	if got := Funcs(); !slices.Equal(got, []int{0, 1, 2}) {
		t.Errorf("Funcs = %v", got)
	}
}
