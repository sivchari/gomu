// Package buildflags classifies the flags forwarded after "--" so that every
// stage of a run (file discovery, type analysis, compilation, test execution)
// sees the same Go build configuration.
package buildflags

import (
	"os"
	"slices"
	"strings"
)

// ProtectGitIndexEnv is the environment entry that keeps Git, as run by a
// child process for VCS stamping, from refreshing the index.
const ProtectGitIndexEnv = "GIT_OPTIONAL_LOCKS=0"

// GoEnv optionally prevents VCS stamping in a child Go command from refreshing the user's
// Git index. Git can still read the same status and revision for the build.
func GoEnv(protectIndex bool) []string {
	env := os.Environ()
	if protectIndex {
		env = append(env, ProtectGitIndexEnv)
	}

	return env
}

// buildValueFlags are "go build" flags that take a value, either as
// "-flag=value" or as a separate "-flag value" argument.
var buildValueFlags = map[string]bool{
	"tags":          true,
	"mod":           true,
	"modfile":       true,
	"gcflags":       true,
	"ldflags":       true,
	"asmflags":      true,
	"gccgoflags":    true,
	"buildmode":     true,
	"compiler":      true,
	"installsuffix": true,
	"pgo":           true,
	"pkgdir":        true,
	"toolexec":      true,
	"covermode":     true,
	"coverpkg":      true,
	"p":             true,
}

// buildBoolFlags are "go build" flags that take no value.
var buildBoolFlags = map[string]bool{
	"race":       true,
	"msan":       true,
	"asan":       true,
	"cover":      true,
	"trimpath":   true,
	"linkshared": true,
	"modcacherw": true,
	"a":          true,
	"n":          true,
	"v":          true,
	"x":          true,
	"work":       true,
	"buildvcs":   true,
}

// discoveryValueFlags and discoveryBoolFlags are the "go build" flags that
// change which files belong to a package or how modules resolve, and that
// "go list" also accepts. Flags that only tune compilation (-gcflags, -ldflags,
// -cover and friends) or print commands (-n, -x) are left out.
var (
	discoveryValueFlags = map[string]bool{
		"tags":     true,
		"mod":      true,
		"modfile":  true,
		"compiler": true,
	}
	discoveryBoolFlags = map[string]bool{
		"race":       true,
		"msan":       true,
		"asan":       true,
		"modcacherw": true,
	}
)

// Build returns the subset of testArgs that are also valid "go build" flags,
// since go build rejects test-only flags such as -short or -run.
func Build(testArgs []string) []string {
	return filter(testArgs, buildValueFlags, buildBoolFlags)
}

// Discovery returns the subset of testArgs that decides which production files
// the active build includes (such as -tags or -race) and that "go list"
// accepts. Test-selection flags such as -run are dropped, so they never change
// which files can be mutated.
func Discovery(testArgs []string) []string {
	return filter(testArgs, discoveryValueFlags, discoveryBoolFlags)
}

// filter keeps the arguments naming a flag in valueFlags (with its value,
// inline or as the next argument) or boolFlags, preserving their order.
func filter(testArgs []string, valueFlags, boolFlags map[string]bool) []string {
	var kept []string

	for i := 0; i < len(testArgs); i++ {
		arg := testArgs[i]

		name, hasValue := parseFlagName(arg)
		if name == "" {
			continue
		}

		switch {
		case valueFlags[name]:
			kept = append(kept, arg)

			if !hasValue && i+1 < len(testArgs) {
				i++

				kept = append(kept, testArgs[i])
			}
		case boolFlags[name]:
			kept = append(kept, arg)
		}
	}

	return kept
}

// parseFlagName extracts the flag name (without leading dashes) from a
// "-flag", "--flag" or "-flag=value" argument, and reports whether it carries
// an inline value. It returns an empty name for anything that is not a flag.
func parseFlagName(arg string) (name string, hasValue bool) {
	if !strings.HasPrefix(arg, "-") {
		return "", false
	}

	trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", false
	}

	if idx := strings.Index(trimmed, "="); idx >= 0 {
		return trimmed[:idx], true
	}

	return trimmed, false
}

// testValueFlags are "go test" flags that take a value and that the test
// binary understands as "-test.<name>".
var testValueFlags = map[string]bool{
	"bench":                true,
	"benchtime":            true,
	"blockprofile":         true,
	"blockprofilerate":     true,
	"count":                true,
	"coverprofile":         true,
	"cpu":                  true,
	"cpuprofile":           true,
	"fuzz":                 true,
	"fuzzcachedir":         true,
	"fuzzminimizetime":     true,
	"fuzztime":             true,
	"gocoverdir":           true,
	"list":                 true,
	"memprofile":           true,
	"memprofilerate":       true,
	"mutexprofile":         true,
	"mutexprofilefraction": true,
	"outputdir":            true,
	"parallel":             true,
	"run":                  true,
	"shuffle":              true,
	"skip":                 true,
	"timeout":              true,
	"trace":                true,
}

// testBoolFlags are "go test" flags without a value that the test binary
// understands as "-test.<name>".
var testBoolFlags = map[string]bool{
	"benchmem": true,
	"failfast": true,
	"fullpath": true,
	"short":    true,
	"v":        true,
}

// execFlag names the "go test" flag whose value is the program the test binary
// is run through.
const execFlag = "exec"

// TestRun is what flags of "go test" ask of a run of a compiled test binary.
type TestRun struct {
	// Flags are the -test.* flags of the binary.
	Flags []string
	// Own are the arguments "go test" does not know, such as the flags of the
	// tests, which the binary gets after every other argument.
	Own []string
	// Positional are the ones of Own that are neither a flag nor its value, as
	// a package is.
	Positional []string
	// Exec is the program the binary is run through, from -exec.
	Exec []string
	// JSON is -json: test2json converts the output of the binary.
	JSON bool
	// Vet is the value of -vet, which "go test -c" applies.
	Vet string
}

// Split translates testArgs into the run of a compiled test binary. Flags that
// only "go build" understands (see Build) are dropped, since they were applied
// when the binary was built.
func Split(testArgs []string) TestRun {
	var run TestRun

	// open is set after a flag "go test" does not know that came without "=",
	// whose value the next argument is unless that is a flag.
	open := false

	for i := 0; i < len(testArgs); i++ {
		arg, mayBeValue := testArgs[i], open
		open = false

		name, inline := parseFlagName(arg)
		if rest, ok := strings.CutPrefix(name, "test."); ok && (testValueFlags[rest] || testBoolFlags[rest]) {
			name = rest
		}

		_, value, _ := strings.Cut(arg, "=")

		if !inline && (testValueFlags[name] || buildValueFlags[name] || name == execFlag || name == "vet") && i+1 < len(testArgs) {
			i++
			value, inline = testArgs[i], true
		}

		switch {
		case testValueFlags[name] && inline, testBoolFlags[name] && inline:
			run.Flags = append(run.Flags, "-test."+name+"="+value)
		case testBoolFlags[name]:
			run.Flags = append(run.Flags, "-test."+name)
		case name == execFlag && inline:
			run.Exec = splitQuoted(value)
		case name == "vet" && inline:
			run.Vet = value
		case name == "json":
			run.JSON = !inline || value == "true"
		case buildValueFlags[name], buildBoolFlags[name]:
		default:
			run.Own = append(run.Own, arg)
			open = name != "" && !inline

			if name == "" && (!mayBeValue || strings.HasPrefix(arg, "-")) {
				run.Positional = append(run.Positional, arg)
			}
		}
	}

	return run
}

// FlagsSuffice reports whether Flags are all it takes to run the binary, which
// they are not with -exec, -json, -vet or a flag of the tests.
func (r TestRun) FlagsSuffice() bool {
	return len(r.Own) == 0 && r.Exec == nil && !r.JSON && r.Vet == ""
}

// RunFlags returns the flags in goflags, a value of GOFLAGS, that say how tests
// are run. The go command reads the build flags there itself, and -vet yields to
// the one gomu gives it.
func RunFlags(goflags string) []string {
	return slices.DeleteFunc(splitQuoted(goflags), func(flag string) bool {
		name, _ := parseFlagName(flag)
		name = strings.TrimPrefix(name, "test.")

		return !testValueFlags[name] && !testBoolFlags[name] && name != execFlag && name != "json"
	})
}

// splitQuoted splits s at white space, as the go command splits GOFLAGS and
// -exec: a field that starts with a quote ends at the next one.
func splitQuoted(s string) []string {
	var fields []string

	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		end := " \t\r\n"
		if s[0] == '\'' || s[0] == '"' {
			end, s = s[:1], s[1:]
		}

		i := strings.IndexAny(s, end)
		if i < 0 {
			return append(fields, s)
		}

		fields, s = append(fields, s[:i]), s[i+1:]
	}

	return fields
}

// HasTestFlag reports whether testArgs set the go test flag name, in either
// "-name", "-name=value" or "-test.name" form.
func HasTestFlag(testArgs []string, name string) bool {
	for _, arg := range testArgs {
		if n, _ := parseFlagName(arg); n == name || n == "test."+name {
			return true
		}
	}

	return false
}
