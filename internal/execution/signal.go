package execution

import (
	"errors"
	"regexp"

	"github.com/sivchari/gomu/internal/mutation"
)

// A test process that ends by SIGKILL, SIGTERM, SIGINT or SIGHUP that gomu did
// not send was stopped from outside, by the OOM killer, a user or a CI runner:
// no test failed, so it decides nothing. A crash of the code under test exits
// with status 2, or ends by a signal such as SIGSEGV or SIGABRT, and is a kill.
// A mutant that sends one of the four to its own process, say by no longer
// handling it, cannot be told apart and decides nothing either.
func fromOutside(signal string) bool {
	switch signal {
	case "killed", "terminated", "interrupt", "hangup":
		return true
	}

	return false
}

// reportedTail is how the output of "go test" ends when its test binary did not
// exit by itself: the signal, then the go command's own FAIL lines. Anything a
// test prints comes before the line its binary or the go command adds when it
// fails in an ordinary way, so it does not match.
var reportedTail = regexp.MustCompile(`(?m)^signal: ([a-z]+)\nFAIL\t[^\n]*\n(?:FAIL\n)?\z`)

// reportedSignal returns the signal from outside that "go test" says ended its
// test binary, or "".
func reportedSignal(output string) string {
	if m := reportedTail.FindStringSubmatch(output); m != nil && fromOutside(m[1]) {
		return m[1]
	}

	return ""
}

// killedFromOutside is the Error of a result whose run was ended by signal.
func killedFromOutside(signal string) string {
	return "the tests were ended from outside, so they decide nothing (signal: " + signal + ")"
}

// toolSignal matches the line with which the go command says that a tool it
// ran, such as the compiler or the linker, was ended by a signal: the package,
// then the tool. A diagnostic of the compiler has no such space after the first
// colon, since a line number follows its file name.
var toolSignal = regexp.MustCompile(`(?m)^[^:\s]+(?: \[[^\]\n]*\])?: [^:\n]+: signal: ([a-z]+)$`)

// killedToolSignal returns the signal from outside that the go command says
// ended one of its tools, or "".
func killedToolSignal(output string) string {
	for _, m := range toolSignal.FindAllStringSubmatch(output, -1) {
		if fromOutside(m[1]) {
			return m[1]
		}
	}

	return ""
}

// errCheckUndecided is wrapped by the error of a compile check that says nothing
// about whether the code compiles: the go command did not run to its end.
var errCheckUndecided = errors.New("execution: the compile check decides nothing")

// compileFailed is the result of a mutant whose compile check failed with err:
// one that does not compile, unless the check decides nothing.
func compileFailed(result mutation.Result, err error) mutation.Result {
	if errors.Is(err, errCheckUndecided) {
		result.Status = mutation.StatusError
		result.Error = err.Error()

		return result
	}

	return notViable(result, err.Error())
}
