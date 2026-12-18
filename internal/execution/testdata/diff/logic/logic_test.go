package logic

import "testing"

func TestNode(t *testing.T) {
	var nilNode *Node
	if nilNode.Value() != -1 {
		t.Fatal("nil node")
	}

	n := &Node{val: 4}
	if n.Value() != 4 || (&Node{val: -4}).Value() != -1 {
		t.Fatal("node")
	}
}

func TestOperators(t *testing.T) {
	if !Both(true, true) || Both(true, false) || Both(false, true) {
		t.Fatal("Both")
	}

	if !Either(true, false) || !Either(false, true) || Either(false, false) {
		t.Fatal("Either")
	}

	if Not(true) || !Not(false) {
		t.Fatal("Not")
	}

	if Guard(true) != 1 || Guard(false) != 0 {
		t.Fatal("Guard")
	}
}

func TestLoops(t *testing.T) {
	if FirstNeg([]int{1, -2, 3}) != 1 || FirstNeg(nil) != -1 {
		t.Fatal("FirstNeg")
	}

	if SumUntil([]int{1, 2, -3, 4, 9, 5}, 9) != 7 {
		t.Fatal("SumUntil")
	}

	if Grow(5) != 6 {
		t.Fatalf("Grow(5) = %d", Grow(5))
	}
}

func TestParse(t *testing.T) {
	if _, err := Parse(""); err == nil {
		t.Fatal("empty must fail")
	}

	if n, err := Parse("12"); err != nil || n != 12 {
		t.Fatal("12")
	}

	// A bad number is not checked, so nilifying its error survives.
	_, _ = Parse("x")
}
