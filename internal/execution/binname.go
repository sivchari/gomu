package execution

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// builtBinary returns the test binary that "go test -c" wrote into the
// directory built, under the name "go test" runs it by on goos, or an empty
// path if it wrote none, as for a package without tests.
func builtBinary(built, goos string) (string, error) {
	entries, err := os.ReadDir(built)

	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && len(entries) == 0:
		return "", nil
	case err != nil:
		// The build's outcome is unknown.
		return "", fmt.Errorf("failed to find the test binary: %w", err)
	}

	name := entries[0].Name()
	bin := filepath.Join(built, name)

	run := runName(goos, name)
	if run == name {
		return bin, nil
	}

	// Out of built, so that another build finds only its own binary there.
	renamed := filepath.Join(filepath.Dir(built), run)
	if err := os.Rename(bin, renamed); err != nil {
		return "", fmt.Errorf("failed to name the test binary: %w", err)
	}

	return renamed, nil
}

// runName returns the file name by which "go test" runs on goos the binary that
// "go test -c" writes as name.
//
// The two differ on Windows, which asks for elevated rights to start a program
// that looks like an installer by its name, so "go test" runs such a binary as
// test.test.exe (windowsBadWords in cmd/go/internal/test).
func runName(goos, name string) string {
	installer := func(word string) bool { return strings.Contains(name, word) }

	if goos == "windows" && slices.ContainsFunc([]string{"install", "patch", "setup", "update"}, installer) {
		return "test.test.exe"
	}

	return name
}
