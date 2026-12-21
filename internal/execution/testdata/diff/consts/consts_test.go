package consts

import "testing"

func TestExpr(t *testing.T) {
	if Expr(6) != 1 || Expr(-1) != 2 || Expr(0) != 0 {
		t.Error("Expr")
	}
}

func TestFloat(t *testing.T) {
	if got := Float(0.1); got != "0.1" {
		t.Errorf("Float = %s", got)
	}
}

func TestTimeout(t *testing.T) {
	// The second call is not looked at.
	if d, h, b, n := Timeout(1); d != 5e9 || h != 0 || b != 5 || n != 7 {
		t.Errorf("Timeout = %v %v %v %v", d, h, b, n)
	}
}

func TestShift(t *testing.T) {
	if Shift(1) != 8 || len(Arr) != K+1 {
		t.Error("Shift")
	}
}

func TestHalf(t *testing.T) {
	if Half(100, 6) != 53 {
		t.Errorf("Half = %d", Half(100, 6))
	}
}
