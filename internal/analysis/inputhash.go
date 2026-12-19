package analysis

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// listFields are the fields of "go list -json" that the hash is made of.
const listFields = "ImportPath,Dir,ForTest,Standard,Module,Deps," +
	"GoFiles,CgoFiles,CFiles,CXXFiles,MFiles,HFiles,FFiles,SFiles,SwigFiles,SwigCXXFiles,SysoFiles,EmbedFiles," +
	"TestGoFiles,XTestGoFiles,TestEmbedFiles,XTestEmbedFiles,Error,DepsErrors"

// listedPackage is a package as "go list -json" reports it.
type listedPackage struct {
	ImportPath string
	Dir        string
	ForTest    string
	Standard   bool
	Module     *struct {
		Path    string
		Version string
		Main    bool
		Replace *struct {
			Path    string
			Version string
		}
	}
	Deps       []string
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }

	GoFiles, CgoFiles, CFiles, CXXFiles, MFiles, HFiles, FFiles, SFiles []string
	SwigFiles, SwigCXXFiles, SysoFiles, EmbedFiles                      []string
	TestGoFiles, XTestGoFiles, TestEmbedFiles, XTestEmbedFiles          []string
}

// files returns every file of the package that goes into a build of it or of
// its tests, relative to Dir.
func (p *listedPackage) files() []string {
	var all []string

	for _, list := range [][]string{
		p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
		p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles,
		p.TestGoFiles, p.XTestGoFiles, p.TestEmbedFiles, p.XTestEmbedFiles,
	} {
		all = append(all, list...)
	}

	slices.Sort(all)

	return slices.Compact(all)
}

// local reports whether the package's files belong to the project being tested
// rather than to a downloaded module: the main module, a module of the
// workspace, or a module replaced by a directory.
func (p *listedPackage) local() bool {
	if p.Module == nil {
		return true
	}

	return p.Module.Main || (p.Module.Replace != nil && p.Module.Replace.Version == "")
}

// InputHasher hashes everything that can change the verdict of a mutant of a
// package: the contents of the files compiled into the package's test binary
// that belong to the project, the versions of the other modules, the test data,
// the go.mod and go.sum files, the Go toolchain and platform, the build flags,
// and options the caller gives. Anything else, such as environment variables
// or files a test reads from outside the module, cannot be seen.
//
// Contents are hashed, so any edit to such a file, a comment included, changes
// the hash of every package built with it.
type InputHasher struct {
	byPath map[string]*listedPackage
	byDir  map[string]string // package directory -> import path
	global string

	mu       sync.Mutex
	pkgHash  map[string]string
	testdata map[string]string
}

// NewInputHasher lists, with the go command, the packages under dir and what
// each is built from. buildFlags are "go list" flags such as -tags, env is the
// environment of the go command (nil means this process's), and options
// describes whatever else the caller's verdicts depend on.
func NewInputHasher(dir string, buildFlags, env []string, options string) (*InputHasher, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to get absolute path: %w", err)
	}

	if env == nil {
		env = os.Environ()
	}

	env = append(withoutVar(env, "PWD"), "PWD="+absDir)

	h := &InputHasher{
		byPath:   make(map[string]*listedPackage),
		byDir:    make(map[string]string),
		pkgHash:  make(map[string]string),
		testdata: make(map[string]string),
	}

	if err := h.list(absDir, buildFlags, env); err != nil {
		return nil, err
	}

	global, err := globalHash(absDir, buildFlags, env, options)
	if err != nil {
		return nil, err
	}

	h.global = global

	return h, nil
}

// list reads the packages under dir and everything they are built from.
func (h *InputHasher) list(dir string, buildFlags, env []string) error {
	args := append([]string{"list", "-e", "-test", "-deps", "-json=" + listFields}, buildFlags...)
	args = append(args, "./...")

	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = env

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list failed: %w: %s", err, strings.TrimSpace(stderr.String()))
	}

	dec := json.NewDecoder(bytes.NewReader(out))

	for {
		var p listedPackage

		if err := dec.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}

			return fmt.Errorf("failed to read the go list output: %w", err)
		}

		h.byPath[p.ImportPath] = &p

		if p.ForTest == "" && !p.Standard && p.Dir != "" && !strings.HasSuffix(p.ImportPath, ".test") && !strings.Contains(p.ImportPath, " ") {
			h.byDir[filepath.Clean(p.Dir)] = p.ImportPath
		}
	}

	return nil
}

// globalHash hashes what every package of the module has in common.
func globalHash(dir string, buildFlags, env []string, options string) (string, error) {
	cmd := exec.Command("go", "env", "-json", "GOVERSION", "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOEXPERIMENT", "GOWORK", "GOMOD")
	cmd.Dir = dir
	cmd.Env = env

	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go env failed: %w", err)
	}

	var goEnv map[string]string

	if err := json.Unmarshal(out, &goEnv); err != nil {
		return "", fmt.Errorf("failed to read the go env output: %w", err)
	}

	sum := sha256.New()

	for _, k := range []string{"GOVERSION", "GOOS", "GOARCH", "CGO_ENABLED", "GOFLAGS", "GOEXPERIMENT"} {
		writePart(sum, k+"="+goEnv[k])
	}

	writePart(sum, "flags="+strings.Join(buildFlags, "\x00"))
	writePart(sum, "options="+options)

	var sidecars []string

	if mod := goEnv["GOMOD"]; mod != "" && mod != os.DevNull {
		sidecars = append(sidecars, mod, filepath.Join(filepath.Dir(mod), "go.sum"))
	}

	if work := goEnv["GOWORK"]; work != "" {
		sidecars = append(sidecars, work, work+".sum")
	}

	for _, f := range sidecars {
		content, err := os.ReadFile(f)

		switch {
		case err == nil:
			writePart(sum, f+"\x00"+string(content))
		case errors.Is(err, fs.ErrNotExist):
			writePart(sum, f+"\x00absent")
		default:
			return "", fmt.Errorf("failed to read %s: %w", f, err)
		}
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// writePart writes s to h with a separator that keeps parts from running
// together.
func writePart(h hash.Hash, s string) {
	fmt.Fprintf(h, "%d:%s\n", len(s), s)
}

// withoutVar returns env without the variable name.
func withoutVar(env []string, name string) []string {
	kept := make([]string, 0, len(env))

	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			kept = append(kept, kv)
		}
	}

	return kept
}

// PackageHash returns the hash of the inputs of the package in dir. It returns
// an error, and so no hash to compare, when the package is unknown to the go
// command, does not load, or has a file that cannot be read.
func (h *InputHasher) PackageHash(dir string) (string, error) {
	importPath, ok := h.byDir[filepath.Clean(dir)]
	if !ok {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			importPath, ok = h.byDir[filepath.Clean(resolved)]
		}
	}

	if !ok {
		return "", fmt.Errorf("the go command does not list a package in %s", dir)
	}

	// The test binary is built from the package, its tests, and what they
	// import; a package without tests is only built.
	top := h.byPath[importPath+".test"]
	if top == nil {
		top = h.byPath[importPath]
	}

	if err := listError(top); err != nil {
		return "", err
	}

	closure := append(slices.Clone(top.Deps), top.ImportPath)
	slices.Sort(closure)

	sum := sha256.New()
	writePart(sum, h.global)

	for _, path := range closure {
		dep, err := h.dependencyHash(path)
		if err != nil {
			return "", err
		}

		writePart(sum, path+"\x00"+dep)
	}

	data, err := h.testdataHash(filepath.Join(filepath.Clean(dir), "testdata"))
	if err != nil {
		return "", err
	}

	writePart(sum, data)

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// listError returns why the go command could not load p or what it imports.
func listError(p *listedPackage) error {
	if p.Error != nil {
		return fmt.Errorf("package %s does not load: %s", p.ImportPath, p.Error.Err)
	}

	if len(p.DepsErrors) > 0 {
		return fmt.Errorf("a dependency of %s does not load: %s", p.ImportPath, p.DepsErrors[0].Err)
	}

	return nil
}

// dependencyHash returns what the build of a package depends on that is its
// own: the contents of its files if they belong to the project, the version of
// its module if it was downloaded.
func (h *InputHasher) dependencyHash(importPath string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if sum, ok := h.pkgHash[importPath]; ok {
		return sum, nil
	}

	sum, err := h.computeDependencyHash(importPath)
	if err != nil {
		return "", err
	}

	h.pkgHash[importPath] = sum

	return sum, nil
}

func (h *InputHasher) computeDependencyHash(importPath string) (string, error) {
	p := h.byPath[importPath]

	switch {
	case p == nil:
		return "", fmt.Errorf("the go command did not list %s", importPath)
	case p.Standard:
		// Fixed by the Go version, which is part of the global hash.
		return "std", nil
	case strings.HasSuffix(p.ImportPath, ".test") && p.ForTest == "":
		// The generated main of a test binary: it follows from the test files.
		return "testmain", nil
	}

	if err := listError(p); err != nil {
		return "", err
	}

	if !p.local() {
		path, version := p.Module.Path, p.Module.Version

		if p.Module.Replace != nil {
			path, version = p.Module.Replace.Path, p.Module.Replace.Version
		}

		return "module " + path + "@" + version, nil
	}

	sum := sha256.New()

	for _, name := range p.files() {
		path := name
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.Dir, name)
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("failed to read %s: %w", path, err)
		}

		writePart(sum, name+"\x00"+string(content))
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

// testdataHash hashes the names and contents of the files under dir, which is
// a package's testdata directory; it is empty if there is none.
func (h *InputHasher) testdataHash(dir string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if sum, ok := h.testdata[dir]; ok {
		return sum, nil
	}

	sum := sha256.New()

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir && errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}

			return fmt.Errorf("failed to walk %s: %w", path, err)
		}

		rel, _ := filepath.Rel(dir, path)

		if !d.Type().IsRegular() {
			writePart(sum, filepath.ToSlash(rel)+"\x00"+d.Type().String())

			return nil
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}

		writePart(sum, filepath.ToSlash(rel)+"\x00"+string(content))

		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to hash %s: %w", dir, err)
	}

	result := hex.EncodeToString(sum.Sum(nil))
	h.testdata[dir] = result

	return result, nil
}
