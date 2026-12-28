package execution

import (
	"path/filepath"
	"testing"

	"github.com/sivchari/gomu/internal/mutation"
)

const vetSensitiveFixture = `package main

import "fmt"

func Describe(x int) string {
	return fmt.Sprintf("%d", x)
}

func main() {
	println(Describe(1))
}
`

// vetSensitiveTestFixture exercises Describe without asserting on its output,
// so only vet - not a test - can reject the empty format string.
const vetSensitiveTestFixture = `package main

import "testing"

func TestDescribe(t *testing.T) {
	_ = Describe(1)
}
`

func TestRunSingleMutation_VetFailureIsNotKilled(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	t.Parallel()

	dir := newTestModule(t, map[string]string{
		"main.go":      vetSensitiveFixture,
		"main_test.go": vetSensitiveTestFixture,
	})

	engine, err := New()
	if err != nil {
		t.Fatalf("failed to create engine: %v", err)
	}
	defer engine.Close()

	mutant := mutation.Mutant{
		ID:       "vet-format",
		Type:     "string_literal",
		FilePath: filepath.Join(dir, "main.go"),
		Line:     6,
		Column:   21,
		Original: `"%d"`,
		Mutated:  `""`,
	}

	result := engine.runSingleMutation(mutant, 60)

	// The test never inspects the string, so no test can catch this mutant.
	// A KILLED here means go test's built-in vet pass rejected the package.
	if result.Status != mutation.StatusSurvived {
		t.Errorf("expected status %v, got %v\nError: %s\nOutput: %s",
			mutation.StatusSurvived, result.Status, result.Error, result.Output)
	}
}
