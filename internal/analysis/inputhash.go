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

// buildFiles returns the files that go into a build of the package as something
// others import, relative to Dir: its own tests are not part of it.
func (p *listedPackage) buildFiles() []string {
	var all []string

	for _, list := range [][]string{
		p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
		p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles,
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
// the go.mod and go.sum files, the Go toolchain and platform, the settings of
// the C compiler, the build flags, and options the caller gives. Anything else,
// such as environment variables or files a test reads from outside the module,
// cannot be seen.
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
	inputs   map[string]*PackageInputs // by import path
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
		inputs:   make(map[string]*PackageInputs),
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
	// The generated test mains are main packages, which the go command would
	// otherwise stamp with the repository's state, at the cost of several git
	// commands over the whole repository; nothing here reads the stamp. A
	// -buildvcs of the caller comes later and so wins.
	args := append([]string{"list", "-e", "-test", "-deps", "-buildvcs=false", "-json=" + listFields}, buildFlags...)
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

// buildEnv are the settings of the go command that decide what it builds.
var buildEnv = []string{
	"GOVERSION", "GOOS", "GOARCH", "GOFLAGS", "GOEXPERIMENT", "GOFIPS140",
	"GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	"CGO_ENABLED", "CC", "CXX", "CGO_CFLAGS", "CGO_CPPFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS",
}

// globalHash hashes what every package of the module has in common.
func globalHash(dir string, buildFlags, env []string, options string) (string, error) {
	cmd := exec.Command("go", append([]string{"env", "-json", "GOWORK", "GOMOD"}, buildEnv...)...)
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

	for _, k := range buildEnv {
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

	// Only the file names are hashed, not the directories: the same module
	// checked out elsewhere has the same inputs.
	for _, f := range sidecars {
		content, err := os.ReadFile(f)
		name := filepath.Base(f)

		switch {
		case err == nil:
			writePart(sum, name+"\x00"+string(content))
		case errors.Is(err, fs.ErrNotExist):
			writePart(sum, name+"\x00absent")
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

// PackageInputs is everything that decides the verdicts of the mutants of one
// package, in parts: a verdict may be kept while the functions it depends on are
// as they were, so what is one function's is told apart from what belongs to the
// package as a whole.
type PackageInputs struct {
	// Global is the hash of what no single function owns: the packages it is
	// built with, the module, the toolchain and the options, the test data, and
	// in the package's own files the imports that run code, type, constant and
	// variable declarations, init functions, the set of methods of each type,
	// and the directives. A change to any of it can change any verdict.
	Global string
	// Funcs maps the key of each function of the package, test files included,
	// to the hash of its declaration. Comments and layout are not part of it.
	Funcs map[string]string
	// Tests is the hash of the functions the test files declare, which is what
	// changes when a test is added, removed or edited.
	Tests string
	// Whole is the hash of everything: Global and every function.
	Whole string
	// TestFiles are the test files of the package that the build includes, with
	// their absolute paths.
	TestFiles []string
}

// PackageHash returns the hash of all the inputs of the package in dir, which
// is Whole of its PackageInputs. It returns an error, and so no hash to
// compare, when the package is unknown to the go command, does not load, or has
// a file that cannot be read or parsed.
func (h *InputHasher) PackageHash(dir string) (string, error) {
	in, err := h.Inputs(dir)
	if err != nil {
		return "", err
	}

	return in.Whole, nil
}

// Inputs returns the inputs of the package in dir; see PackageHash for when it
// cannot.
func (h *InputHasher) Inputs(dir string) (*PackageInputs, error) {
	importPath, ok := h.importPath(dir)
	if !ok {
		return nil, fmt.Errorf("the go command does not list a package in %s", dir)
	}

	h.mu.Lock()
	cached := h.inputs[importPath]
	h.mu.Unlock()

	if cached != nil {
		return cached, nil
	}

	in, err := h.computeInputs(importPath)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.inputs[importPath] = in
	h.mu.Unlock()

	return in, nil
}

// importPath returns the import path of the listed package in dir.
func (h *InputHasher) importPath(dir string) (string, bool) {
	importPath, ok := h.byDir[filepath.Clean(dir)]
	if !ok {
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			importPath, ok = h.byDir[filepath.Clean(resolved)]
		}
	}

	return importPath, ok
}

// EmbeddedFiles returns the files that the listed packages of the project
// embed, as absolute paths.
func (h *InputHasher) EmbeddedFiles() []string {
	var files []string

	for _, p := range h.byPath {
		if p.Standard || !p.local() {
			continue
		}

		for _, list := range [][]string{p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles} {
			for _, name := range list {
				files = append(files, ownPath(p, name))
			}
		}
	}

	slices.Sort(files)

	return slices.Compact(files)
}

// ownPackages are the entries of "go list" that are built from the files of the
// package at importPath: the package, with its test files, and its external
// tests. They are hashed by function rather than by file.
func ownPackages(importPath string) map[string]bool {
	test := " [" + importPath + ".test]"

	return map[string]bool{
		importPath:                  true,
		importPath + test:           true,
		importPath + "_test":        true,
		importPath + "_test" + test: true,
		importPath + ".test":        true,
	}
}

func (h *InputHasher) computeInputs(importPath string) (*PackageInputs, error) {
	// The test binary is built from the package, its tests, and what they
	// import; a package without tests is only built.
	top := h.byPath[importPath+".test"]
	if top == nil {
		top = h.byPath[importPath]
	}

	if err := listError(top); err != nil {
		return nil, err
	}

	own := ownPackages(importPath)

	closure := append(slices.Clone(top.Deps), top.ImportPath)
	slices.Sort(closure)

	sum := sha256.New()
	writePart(sum, h.global)

	for _, path := range closure {
		if own[path] {
			continue
		}

		dep, err := h.dependencyHash(path)
		if err != nil {
			return nil, err
		}

		writePart(sum, path+"\x00"+dep)
	}

	p := h.byPath[importPath]

	data, err := h.testdataHash(filepath.Join(filepath.Clean(p.Dir), "testdata"))
	if err != nil {
		return nil, err
	}

	writePart(sum, data)

	in := &PackageInputs{Funcs: make(map[string]string)}

	testFuncs := make(map[string]string)

	if err := h.hashOwnFiles(p, sum, in, testFuncs); err != nil {
		return nil, err
	}

	in.Global = hex.EncodeToString(sum.Sum(nil))
	in.Tests = hashFuncs(testFuncs)

	whole := sha256.New()
	writePart(whole, in.Global)
	writePart(whole, hashFuncs(in.Funcs))

	in.Whole = hex.EncodeToString(whole.Sum(nil))

	return in, nil
}

// hashFuncs hashes a map of function hashes, in the order of the keys.
func hashFuncs(funcs map[string]string) string {
	keys := make([]string, 0, len(funcs))
	for k := range funcs {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	sum := sha256.New()
	for _, k := range keys {
		writePart(sum, k+"\x00"+funcs[k])
	}

	return hex.EncodeToString(sum.Sum(nil))
}

// hashOwnFiles hashes the files of p: Go files by function, with what is not a
// function's written to global, and every other file by its contents. The
// functions go to in.Funcs, and those of test files also to testFuncs.
func (h *InputHasher) hashOwnFiles(p *listedPackage, global hash.Hash, in *PackageInputs, testFuncs map[string]string) error {
	type goFile struct {
		name string
		test bool
	}

	goFiles := make([]goFile, 0, len(p.GoFiles)+len(p.TestGoFiles)+len(p.XTestGoFiles))

	var raw []string

	for _, name := range p.GoFiles {
		goFiles = append(goFiles, goFile{name, false})
	}

	for _, list := range [][]string{p.TestGoFiles, p.XTestGoFiles} {
		for _, name := range list {
			goFiles = append(goFiles, goFile{name, true})
			in.TestFiles = append(in.TestFiles, ownPath(p, name))
		}
	}

	for _, list := range [][]string{
		p.CgoFiles, p.CFiles, p.CXXFiles, p.MFiles, p.HFiles, p.FFiles, p.SFiles,
		p.SwigFiles, p.SwigCXXFiles, p.SysoFiles, p.EmbedFiles, p.TestEmbedFiles, p.XTestEmbedFiles,
	} {
		raw = append(raw, list...)
	}

	slices.SortFunc(goFiles, func(a, b goFile) int { return strings.Compare(a.name, b.name) })
	slices.Sort(raw)

	funcs := make(map[string][]string)
	testKeys := make(map[string]bool)

	for _, f := range goFiles {
		path := ownPath(p, f.name)

		src, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}

		s, err := summarize(path, src)
		if err != nil {
			return err
		}

		if s.global != "" {
			writePart(global, "file\x00"+f.name+"\x00"+s.global)
		}

		for key, hashes := range s.funcs {
			funcs[key] = append(funcs[key], hashes...)

			if f.test {
				testKeys[key] = true
			}
		}
	}

	for _, name := range slices.Compact(raw) {
		path := ownPath(p, name)

		content, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}

		writePart(global, "raw\x00"+name+"\x00"+string(content))
	}

	for key, hashes := range funcs {
		slices.Sort(hashes)

		joined := strings.Join(hashes, ",")

		in.Funcs[key] = joined
		if testKeys[key] {
			testFuncs[key] = joined
		}
	}

	slices.Sort(in.TestFiles)

	return nil
}

// ownPath returns the absolute path of the file name of p, which "go list"
// gives relative to the package's directory.
func ownPath(p *listedPackage, name string) string {
	if filepath.IsAbs(name) {
		return name
	}

	return filepath.Join(p.Dir, name)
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

	for _, name := range p.buildFiles() {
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
