package execution

import "regexp"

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
