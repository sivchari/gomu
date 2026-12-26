package gomu

import (
	"os"
	"testing"

	"github.com/sivchari/gomu/internal/ci"
	"github.com/sivchari/gomu/internal/testenv"
)

// TestMain keeps the tests from reaching GitHub, whatever environment they run
// in. It does so here because parallel tests cannot use t.Setenv.
func TestMain(m *testing.M) {
	for _, name := range []string{"CI_MODE", "GITHUB_TOKEN", "GITHUB_PR_NUMBER", "GITHUB_STEP_SUMMARY"} {
		_ = os.Unsetenv(name)
	}

	// An empty value also replaces a token taken when this process started.
	_ = os.Setenv(ci.TokenEnv, "")
	ci.HideToken()
	testenv.ShareBuilds()

	os.Exit(m.Run())
}
