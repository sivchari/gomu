// Package buildflags classifies the flags forwarded after "--" so that every
// stage of a run (file discovery, type analysis, compilation, test execution)
// sees the same Go build configuration.
package buildflags

import (
	"os"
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

// TestBinary translates testArgs into the flags of a compiled test binary:
// "-run X" becomes "-test.run=X". Flags that only "go build" understands
// (see Build) are dropped, since they were applied when the binary was built.
//
// It reports false when an argument cannot be handed to a test binary
// directly, such as -exec, -json or a positional argument; the caller then has
// to run the tests through the go command instead.
func TestBinary(testArgs []string) ([]string, bool) {
	var args []string

	for i := 0; i < len(testArgs); i++ {
		arg := testArgs[i]

		name, hasValue := parseFlagName(arg)
		if name == "" {
			return nil, false
		}

		// An argument already in the test binary's own form.
		if rest, ok := strings.CutPrefix(name, "test."); ok && (testValueFlags[rest] || testBoolFlags[rest]) {
			args = append(args, "-"+strings.TrimLeft(arg, "-"))

			if !hasValue && testValueFlags[rest] && i+1 < len(testArgs) {
				i++

				args[len(args)-1] += "=" + testArgs[i]
			}

			continue
		}

		// The inline value, when the argument has one.
		_, inline, _ := strings.Cut(arg, "=")

		switch {
		case testValueFlags[name]:
			value := inline

			switch {
			case hasValue:
			case i+1 < len(testArgs):
				i++

				value = testArgs[i]
			default:
				return nil, false
			}

			args = append(args, "-test."+name+"="+value)
		case testBoolFlags[name]:
			if hasValue {
				args = append(args, "-test."+name+"="+inline)
			} else {
				args = append(args, "-test."+name)
			}
		case buildValueFlags[name]:
			// Applied at build time; skip its separate value too.
			if !hasValue && i+1 < len(testArgs) {
				i++
			}
		case buildBoolFlags[name]:
		default:
			return nil, false
		}
	}

	return args, true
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
