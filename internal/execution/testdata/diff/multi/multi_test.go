package multi

import "testing"

func TestTotal(t *testing.T) {
	if Total([]int{1, 2, 3}) != 6 {
		t.Fatal("Total")
	}

	if Rank(1, 2) != 5 {
		t.Fatal("Rank")
	}

	// Where is on line 14 of b.go; a mutant that moved the lines would fail.
	if Where() != 14 {
		t.Fatalf("Where() = %d", Where())
	}
}
