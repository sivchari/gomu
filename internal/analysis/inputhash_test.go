package analysis

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// hashModule is a module of three packages: app depends on lib, and other is
// unrelated. Every package has a test.
func hashModule(t *testing.T) string {
	t.Helper()

	if testing.Short() {
		t.Skip("spawns the Go toolchain")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"go.mod":                  "module example.com/m\n\ngo 1.22\n",
		"lib/lib.go":              "package lib\n\nfunc Add(a, b int) int { return a + b }\n",
		"lib/lib_test.go":         "package lib\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { _ = Add(1, 2) }\n",
		"app/app.go":              "package app\n\nimport \"example.com/m/lib\"\n\nfunc Sum(a, b int) int { return lib.Add(a, b) }\n",
		"app/app_test.go":         "package app\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) { _ = Sum(1, 2) }\n",
		"app/testdata/input.txt":  "one\n",
		"other/other.go":          "package other\n\nfunc One() int { return 1 }\n",
		"other/other_test.go":     "package other\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { _ = One() }\n",
		"app/external_test.go":    "package app_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/app\"\n)\n\nfunc TestExternal(t *testing.T) { _ = app.Sum }\n",
		"other/embedded/note.txt": "note\n",
	} {
		writeModuleFile(t, filepath.Join(root, name), content)
	}

	return root
}

// packageHashes returns the hash of each package directory of the module.
func packageHashes(t *testing.T, root, options string) map[string]string {
	t.Helper()

	h, err := NewInputHasher(root, nil, nil, options)
	if err != nil {
		t.Fatal(err)
	}

	out := make(map[string]string)

	for _, dir := range []string{"lib", "app", "other"} {
		hash, err := h.PackageHash(filepath.Join(root, dir))
		if err != nil {
			t.Fatalf("PackageHash(%s): %v", dir, err)
		}

		if hash == "" {
			t.Fatalf("PackageHash(%s) is empty", dir)
		}

		out[dir] = hash
	}

	return out
}

// changed returns the packages whose hash differs between a and b.
func changed(a, b map[string]string) map[string]bool {
	out := make(map[string]bool)

	for dir := range a {
		if a[dir] != b[dir] {
			out[dir] = true
		}
	}

	return out
}

func wantChanged(t *testing.T, got map[string]bool, dirs ...string) {
	t.Helper()

	want := make(map[string]bool)
	for _, d := range dirs {
		want[d] = true
	}

	for _, d := range []string{"lib", "app", "other"} {
		if got[d] != want[d] {
			t.Errorf("package %s: changed = %v, want %v", d, got[d], want[d])
		}
	}
}

func TestInputHasher_IsStable(t *testing.T) {
	root := hashModule(t)

	wantChanged(t, changed(packageHashes(t, root, ""), packageHashes(t, root, "")))
}

func TestInputHasher_DependencyChangeInvalidatesTheDependent(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "lib/lib.go"), "package lib\n\nfunc Add(a, b int) int { return b + a }\n")

	// lib itself and app, which is built with it; other is untouched.
	wantChanged(t, changed(before, packageHashes(t, root, "")), "lib", "app")
}

func TestInputHasher_TestFileChangeInvalidatesOnlyItsPackage(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "app/app_test.go"), "package app\n\nimport \"testing\"\n\nfunc TestSum(t *testing.T) { _ = Sum(2, 2) }\n")

	wantChanged(t, changed(before, packageHashes(t, root, "")), "app")
}

func TestInputHasher_ExternalTestFileChangeInvalidatesItsPackage(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "app/external_test.go"), "package app_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/m/app\"\n)\n\nfunc TestExternal(t *testing.T) { _ = app.Sum(1, 1) }\n")

	wantChanged(t, changed(before, packageHashes(t, root, "")), "app")
}

func TestInputHasher_UnrelatedPackageChangeInvalidatesNothingElse(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "other/other.go"), "package other\n\nfunc One() int { return 2 }\n")

	wantChanged(t, changed(before, packageHashes(t, root, "")), "other")
}

func TestInputHasher_TestdataChangeInvalidatesItsPackage(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "app/testdata/input.txt"), "two\n")

	wantChanged(t, changed(before, packageHashes(t, root, "")), "app")

	writeModuleFile(t, filepath.Join(root, "app/testdata/added.txt"), "three\n")

	if after := packageHashes(t, root, ""); after["app"] == before["app"] {
		t.Error("a new file under testdata left the hash alone")
	}
}

func TestInputHasher_GoModAndOptionsInvalidateEveryPackage(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "timeout=30")

	wantChanged(t, changed(before, packageHashes(t, root, "timeout=60")), "lib", "app", "other")

	writeModuleFile(t, filepath.Join(root, "go.mod"), "module example.com/m\n\ngo 1.23\n")

	wantChanged(t, changed(before, packageHashes(t, root, "timeout=30")), "lib", "app", "other")
}

func TestInputHasher_BuildFlagsInvalidateEveryPackage(t *testing.T) {
	root := hashModule(t)
	before := packageHashes(t, root, "")

	h, err := NewInputHasher(root, []string{"-tags=integration"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	for dir, old := range before {
		got, err := h.PackageHash(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}

		if got == old {
			t.Errorf("package %s: -tags did not change the hash", dir)
		}
	}
}

// The toolchain and what the go command takes from its environment decide what
// a test binary does as much as the source does.
func TestInputHasher_ToolchainAndGoEnvInvalidateEveryPackage(t *testing.T) {
	root := hashModule(t)

	hash := func(t *testing.T, env ...string) string {
		t.Helper()

		h, err := NewInputHasher(root, nil, append(os.Environ(), env...), "")
		if err != nil {
			t.Fatal(err)
		}

		sum, err := h.PackageHash(filepath.Join(root, "lib"))
		if err != nil {
			t.Fatal(err)
		}

		return sum
	}

	for name, values := range map[string][2]string{
		"GOFLAGS":     {"-tags=a", "-tags=b"},
		"GOOS":        {"linux", "windows"},
		"CGO_ENABLED": {"0", "1"},
		"CC":          {"cc-a", "cc-b"},
		"CGO_CFLAGS":  {"-DA", "-DB"},
		"CGO_LDFLAGS": {"-O1", "-O2"},
		"GOAMD64":     {"v1", "v3"},
		"GOARM64":     {"v8.0", "v8.1"},
	} {
		if hash(t, name+"="+values[0]) == hash(t, name+"="+values[1]) {
			t.Errorf("%s did not change the hash", name)
		}
	}

	t.Run("toolchain", func(t *testing.T) {
		before := hash(t)

		goCommand, err := exec.LookPath("go")
		if err != nil {
			t.Fatal(err)
		}

		self, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}

		bin := t.TempDir()
		fake := filepath.Join(bin, "go")

		if runtime.GOOS == "windows" {
			fake += ".exe"
		}

		if err := os.WriteFile(fake, self, 0o700); err != nil { //nolint:gosec // The test runs it.
			t.Fatal(err)
		}

		t.Setenv(otherToolchain, goCommand)
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

		if hash(t) == before {
			t.Error("another toolchain did not change the hash")
		}
	})
}

func TestInputHasher_EmbeddedFilesAreInputs(t *testing.T) {
	root := hashModule(t)

	writeModuleFile(t, filepath.Join(root, "other/other.go"), "package other\n\nimport _ \"embed\"\n\n//go:embed embedded/note.txt\nvar Note string\n")

	before := packageHashes(t, root, "")

	writeModuleFile(t, filepath.Join(root, "other/embedded/note.txt"), "changed\n")

	wantChanged(t, changed(before, packageHashes(t, root, "")), "other")
}

// writeModuleFile writes content to path, creating its directory.
func writeModuleFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Listing the inputs must not ask git about the repository: every run would pay
// for a status of the whole of it.
func TestNewInputHasher_ListsWithoutVCSStamping(t *testing.T) {
	root := hashModule(t)
	// A directory named .git is what makes the go command stamp a main package.
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o750); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	called := filepath.Join(bin, "called")
	writeModuleFile(t, filepath.Join(bin, "git"), "#!/bin/sh\necho \"$@\" >>\""+called+"\"\nexit 1\n")

	if err := os.Chmod(filepath.Join(bin, "git"), 0o700); err != nil { //nolint:gosec // The test runs it.
		t.Fatal(err)
	}

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if _, err := NewInputHasher(root, nil, nil, ""); err != nil {
		t.Fatal(err)
	}

	if got, err := os.ReadFile(called); err == nil {
		t.Errorf("git was run:\n%s", got)
	}
}

func TestInputHasher_UnknownDirectoryHasNoHash(t *testing.T) {
	root := hashModule(t)

	h, err := NewInputHasher(root, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}

	hash, err := h.PackageHash(filepath.Join(root, "missing"))
	if err == nil && hash != "" {
		t.Errorf("an unknown directory has the hash %q", hash)
	}

	if _, statErr := os.Stat(filepath.Join(root, "missing")); statErr == nil {
		t.Fatal("test setup: the directory exists")
	}
}
