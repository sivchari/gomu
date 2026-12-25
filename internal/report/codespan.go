package report

import "strings"

// CodeSpan returns s as a Markdown code span, whatever backticks s holds, so
// that nothing in s is read as Markdown, HTML or a mention. s must not hold
// line breaks.
func CodeSpan(s string) string {
	if s == "" {
		return "` `"
	}

	longest, run := 0, 0

	for _, r := range s {
		if r != '`' {
			run = 0

			continue
		}

		run++
		longest = max(longest, run)
	}

	if longest == 0 {
		return "`" + s + "`"
	}

	// The fence must be a run of backticks that s does not have, and the
	// spaces, which Markdown drops, keep it apart from those at the ends.
	fence := strings.Repeat("`", longest+1)

	return fence + " " + s + " " + fence
}
