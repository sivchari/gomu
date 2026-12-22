package cases

import "testing"

func TestKind(t *testing.T) {
	for in, want := range map[string]string{"bool": "", "boolfunc": "", "count": "n", "x": "x"} {
		if got := Kind(in); got != want {
			t.Errorf("Kind(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNamed(t *testing.T) {
	if Named("a", 0) != 1 || Named("b", 3) != 2 || Named("b", 5) != 3 || Named("b", 4) != 0 {
		t.Error("Named")
	}
}

func TestTypes(t *testing.T) {
	if Types(1) != 1 || Types([2]string{}) != 2 || Types("") != 0 {
		t.Error("Types")
	}
}
