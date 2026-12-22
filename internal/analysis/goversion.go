package analysis

import (
	"go/version"
	"os/exec"
	"strings"
	"sync"
)

// loopVarFix is the first release whose compiler reads the language version of
// a loop from its file even where a line directive stands before the loop.
const loopVarFix = "go1.26.3"

// goCommandVersions caches GoCommandVersion by directory and environment.
var goCommandVersions sync.Map

// GoCommandVersion returns the version ("go1.26.3") of the go command that
// builds the code in dir, which may be another one than built this program,
// or "" when it cannot be told. env is the environment of the command; nil
// means that of the process.
func GoCommandVersion(dir string, env []string) string {
	key := dir + "\x00" + strings.Join(env, "\x00")

	if v, ok := goCommandVersions.Load(key); ok {
		s, _ := v.(string)

		return s
	}

	cmd := exec.Command("go", "env", "GOVERSION")
	cmd.Dir = dir
	cmd.Env = env

	out, err := cmd.Output()
	if err != nil {
		return ""
	}

	v := releaseOf(string(out))
	goCommandVersions.Store(key, v)

	return v
}

// releaseOf returns the release that the output of "go env GOVERSION" names,
// such as "go1.28" for a development version of it, or "".
func releaseOf(goversion string) string {
	fields := strings.Fields(goversion)
	if len(fields) == 0 {
		return ""
	}

	v, _, _ := strings.Cut(fields[0], "-")
	if !version.IsValid(v) {
		return ""
	}

	return v
}

// LineDirectivesKeepLoopVars reports whether the compiler of the go command of
// version v gives the loops after a line directive the variables their
// language version asks for. Compilers before Go 1.26.3 give each iteration of
// such a loop variables of its own.
func LineDirectivesKeepLoopVars(v string) bool {
	return version.IsValid(v) && version.Compare(v, loopVarFix) >= 0
}
