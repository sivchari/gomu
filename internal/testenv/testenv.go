// Package testenv prepares the environment of the tests that run the go command.
package testenv

import (
	"os"
	"os/exec"
	"strings"
)

// original is GOFLAGS as it was before ShareBuilds added to it.
var original string

// ShareBuilds lets the go commands that the tests start reuse what earlier ones
// built, by adding to GOFLAGS. Call it from TestMain.
//
// Fixtures are written to a new temporary directory every time, which is part
// of the key under which the go command caches a build unless -trimpath is set.
// -count=1 comes with it: without the directory in the key, go test would also
// answer with the result of an earlier run instead of running the tests.
//
// gomu itself must not do this to its users, whose tests may find their files
// by the full paths that -trimpath removes.
func ShareBuilds() {
	// go env, not the environment, also knows what "go env -w" set.
	out, err := exec.Command("go", "env", "GOFLAGS").Output()
	if err != nil {
		return
	}

	original = strings.TrimSpace(string(out))

	_ = os.Setenv("GOFLAGS", strings.TrimSpace(original+" -trimpath -count=1"))
}

// OriginalGOFLAGS returns GOFLAGS as it was before ShareBuilds, for a test that
// needs what ShareBuilds takes away: the full paths of a fixture's sources, or
// a compile that is not answered from the cache.
func OriginalGOFLAGS() string {
	return original
}
