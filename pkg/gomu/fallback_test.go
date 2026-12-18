package gomu

import (
	"bytes"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/execution"
	"github.com/sivchari/gomu/internal/mutation"
)

func TestReportFallbacks(t *testing.T) {
	t.Parallel()

	fb := func(reason string, line int) execution.Fallback {
		return execution.Fallback{Mutant: mutation.Mutant{FilePath: "/x/a.go", Line: line, Column: 2, Description: "d"}, Reason: reason}
	}

	tests := []struct {
		name      string
		fallbacks []execution.Fallback
		verbose   bool
		want      []string
		notWant   []string
	}{
		{name: "none", fallbacks: nil, notWant: []string{"Built on their own"}},
		{
			name:      "one line with the reasons, most common first",
			fallbacks: []execution.Fallback{fb("rare", 1), fb("common", 2), fb("common", 3)},
			want:      []string{"Built on their own: 3 mutant(s) (2: common; 1: rare)\n"},
			notWant:   []string{"a.go:"},
		},
		{
			name:      "more reasons than the summary names",
			fallbacks: []execution.Fallback{fb("r1", 1), fb("r2", 2), fb("r3", 3), fb("r4", 4), fb("r5", 5)},
			want:      []string{"Built on their own: 5 mutant(s) (1: r1; 1: r2; 1: r3; 2 for 2 other reason(s))"},
		},
		{
			name:      "verbose lists each mutant with its reason",
			fallbacks: []execution.Fallback{fb("because", 7)},
			verbose:   true,
			want:      []string{"Built on their own: 1 mutant(s)", "/x/a.go:7:2 d: because\n"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer

			reportFallbacks(&out, tt.fallbacks, tt.verbose)

			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("output lacks %q:\n%s", w, out.String())
				}
			}

			for _, w := range tt.notWant {
				if strings.Contains(out.String(), w) {
					t.Errorf("output has %q:\n%s", w, out.String())
				}
			}
		})
	}
}
