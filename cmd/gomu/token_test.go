package main

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/sivchari/gomu/internal/ci"
)

// The token the action passes to gomu can write to pull requests, so the tests
// gomu runs, and the mutants in them, must not have it. What the user set for
// their tests stays, as with "go test".
func TestRun_TestsDoNotSeeGomuToken(t *testing.T) {
	dir := writeModule(t, map[string]string{
		"add.go": "package m\n\nfunc Add(a, b int) int { return a + b }\n",
		"add_test.go": `package m

import (
	"os"
	"testing"
)

func TestAdd(t *testing.T) {
	if _, ok := os.LookupEnv("GOMU_GITHUB_TOKEN"); ok {
		t.Error("GOMU_GITHUB_TOKEN reached a test")
	}

	if os.Getenv("GITHUB_TOKEN") != "users-own" {
		t.Error("the GITHUB_TOKEN of the user did not reach a test")
	}

	if Add(5, 3) != 8 {
		t.Error("Add(5, 3) != 8")
	}
}
`,
	})

	t.Setenv("GOMU_GITHUB_TOKEN", "for-gomu")
	t.Setenv("GITHUB_TOKEN", "users-own")

	bin, err := buildGomu()
	if err != nil {
		t.Fatalf("go build: %v", err)
	}

	for _, engine := range []string{"schemata", "overlay"} {
		t.Run(engine, func(t *testing.T) {
			// A test that sees the wrong environment fails without any mutant,
			// which gomu reports instead of a verdict.
			cmd := exec.Command(bin, "run", "--incremental=false", "--fresh", "--engine="+engine)
			cmd.Dir = dir

			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("gomu run: %v\n%s", err, out)
			}
		})
	}
}

// action.yaml passes its token as GOMU_GITHUB_TOKEN only to a gomu whose help
// names it, since older versions would not read it.
func TestRunHelp_NamesGomuToken(t *testing.T) {
	t.Parallel()

	if help := newRunCommand().Long; !strings.Contains(help, ci.TokenEnv) {
		t.Errorf("the help of run does not name %s:\n%s", ci.TokenEnv, help)
	}
}
