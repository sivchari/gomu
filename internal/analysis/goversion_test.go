package analysis

import "testing"

func TestReleaseOf_NamesTheReleaseOfAGoVersion(t *testing.T) {
	t.Parallel()

	for output, want := range map[string]string{
		"go1.26.3\n": "go1.26.3", "go1.28-devel_8b66a5f510 Fri Dec 11 2026\n": "go1.28",
		"go1.26.2 X:synctest\n": "go1.26.2", "devel +abc\n": "", "": "",
	} {
		if got := releaseOf(output); got != want {
			t.Errorf("releaseOf(%q) = %q, want %q", output, got, want)
		}
	}

	for v, want := range map[string]bool{"go1.22.0": false, "go1.26": false, "go1.26.2": false, "go1.26.3": true, "go1.27": true, "": false} {
		if got := LineDirectivesKeepLoopVars(v); got != want {
			t.Errorf("LineDirectivesKeepLoopVars(%q) = %v, want %v", v, got, want)
		}
	}
}
