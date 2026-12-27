package analysis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// TestPackage is a package with tests, named by its import path and its
// directory below the root of its module.
type TestPackage struct {
	ImportPath string
	Dir        string
}

// Importers returns, for each package directory of the module in root, the other
// packages of the module whose test binary links it, directly or not, ordered by
// import path. Directories are relative to root. buildFlags are "go list" flags
// such as -tags, and env is the environment of the go command (nil means this
// process's).
func Importers(ctx context.Context, root string, buildFlags, env []string) (map[string][]TestPackage, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve the module root: %w", err)
	}

	if env == nil {
		env = os.Environ()
	}

	args := append([]string{"list", "-e", "-test", "-buildvcs=false", "-json=ImportPath,Dir,Deps"}, buildFlags...)

	cmd := exec.CommandContext(ctx, "go", append(args, "./...")...)
	cmd.Dir = root
	cmd.Env = append(withoutVar(env, "PWD"), "PWD="+root)

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}

	var listed []listedPackage

	// dirs maps an import path to the directory of its package.
	dirs := make(map[string]string)

	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p listedPackage

		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("failed to read the go list output: %w", err)
		}

		listed = append(listed, p)

		// A variant of a package built for a test is listed as "p [q.test]".
		if !strings.Contains(p.ImportPath, " ") && p.Dir != "" {
			if dir, err := filepath.Rel(root, p.Dir); err == nil && filepath.IsLocal(dir) {
				dirs[p.ImportPath] = dir
			}
		}
	}

	importers := make(map[string][]TestPackage)

	for _, p := range listed {
		// The main package the go command generates for the tests of a
		// package depends on everything its test binary links.
		tested, ok := strings.CutSuffix(p.ImportPath, ".test")
		if !ok || dirs[tested] == "" {
			continue
		}

		linked := make(map[string]bool)

		for _, dep := range p.Deps {
			path, _, _ := strings.Cut(dep, " ")
			if dir := dirs[path]; dir != "" && dir != dirs[tested] && !linked[dir] {
				linked[dir] = true
				importers[dir] = append(importers[dir], TestPackage{ImportPath: tested, Dir: dirs[tested]})
			}
		}
	}

	for _, list := range importers {
		slices.SortFunc(list, func(a, b TestPackage) int { return strings.Compare(a.ImportPath, b.ImportPath) })
	}

	return importers, nil
}
