package testenv

import (
	"os"
	"testing"
)

func TestShareBuilds_KeepsWhatGOFLAGSHas(t *testing.T) {
	tests := []struct {
		name, goflags, want string
	}{
		{name: "empty", goflags: "", want: "-trimpath -count=1"},
		{name: "set", goflags: "-mod=mod -v", want: "-mod=mod -v -trimpath -count=1"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// GOENV=off: an empty GOFLAGS must not read what "go env -w" set.
			t.Setenv("GOENV", "off")
			t.Setenv("GOFLAGS", tt.goflags)

			ShareBuilds()

			if got := os.Getenv("GOFLAGS"); got != tt.want {
				t.Errorf("GOFLAGS = %q, want %q", got, tt.want)
			}

			if got := OriginalGOFLAGS(); got != tt.goflags {
				t.Errorf("OriginalGOFLAGS() = %q, want %q", got, tt.goflags)
			}
		})
	}
}
