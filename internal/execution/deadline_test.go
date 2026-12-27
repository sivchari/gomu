package execution

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourcesReadDeadline(t *testing.T) {
	const (
		plainTest = "package p\n\nimport \"testing\"\n\nfunc TestP(t *testing.T) {}\n"
		asks      = "package p\n\nimport \"testing\"\n\nfunc TestP(t *testing.T) { t.Deadline() }\n"
		helper    = "package h\n\nimport \"testing\"\n\nfunc End(t testing.TB, d interface{ Deadline() }) { d.Deadline() }\n"
		uses      = "package p\n\nimport (\n\t\"testing\"\n\n\t\"m/h\"\n)\n\nfunc TestP(t *testing.T) { h.End(t, nil) }\n"
	)

	tests := []struct {
		name  string
		files map[string]string
		want  bool
	}{
		{name: "tests that do not ask", files: map[string]string{"p/p_test.go": plainTest}},
		{name: "a test that asks", files: map[string]string{"p/p_test.go": asks}, want: true},
		{name: "a helper of the module", files: map[string]string{"p/p_test.go": uses, "h/h.go": helper}, want: true},
		{name: "a helper nothing imports", files: map[string]string{"p/p_test.go": plainTest, "h/h.go": helper}},
		{
			name:  "a helper in the package itself",
			files: map[string]string{"p/p_test.go": plainTest, "p/end.go": "package p\n\nimport \"testing\"\n\nfunc end(t *testing.T) { t.Deadline() }\n"},
			want:  true,
		},
		{
			// It is not given a *testing.T.
			name: "a context's deadline outside the tests",
			files: map[string]string{
				"p/p_test.go": plainTest,
				"p/p.go":      "package p\n\nimport \"context\"\n\nfunc end(ctx context.Context) { ctx.Deadline() }\n",
			},
		},
		{
			name:  "scripts run by testscript",
			files: map[string]string{"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n\n\t\"github.com/rogpeppe/go-internal/testscript\"\n)\n\nfunc TestP(t *testing.T) { testscript.Run(t, testscript.Params{}) }\n"},
			want:  true,
		},
		{name: "packages that import each other", files: map[string]string{
			"p/p_test.go": "package p\n\nimport (\n\t\"testing\"\n\n\t\"m/h\"\n)\n\nfunc TestP(t *testing.T) { h.F() }\n",
			"h/h.go":      "package h\n\nimport _ \"m/p\"\n\nfunc F() {}\n",
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			tt.files["go.mod"] = "module m\n\ngo 1.22\n"

			for name, content := range tt.files {
				file := filepath.Join(root, filepath.FromSlash(name))

				if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			if got := sourcesReadDeadline(filepath.Join(root, "p")); got != tt.want {
				t.Errorf("sourcesReadDeadline() = %v, want %v", got, tt.want)
			}
		})
	}
}
