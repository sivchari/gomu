package gomu

import (
	"strings"
	"testing"
)

func TestGroupDigits(t *testing.T) {
	for n, want := range map[int]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 3731: "3,731", 1234567: "1,234,567"} {
		if got := groupDigits(n); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestReuseSummary(t *testing.T) {
	want := "Reused 3,731 of 3,965 results from the last run; --fresh reruns them"
	if got := reuseSummary(3731, 3965); got != want {
		t.Errorf("reuseSummary = %q, want %q", got, want)
	}
}

func TestNoFilesMessage(t *testing.T) {
	if got := noFilesMessage(&RunOptions{}); got != "No files to mutate" {
		t.Errorf("message without incremental = %q", got)
	}

	for opts, want := range map[*RunOptions]string{
		{Incremental: true, BaseBranch: "main"}:                  "main",
		{Incremental: true, BaseBranch: "main", BaseSHA: "abc1"}: "abc1",
	} {
		got := noFilesMessage(opts)
		if !strings.Contains(got, want) || !strings.Contains(got, "--incremental=false") {
			t.Errorf("message = %q, want one naming %q and the flag to run all files", got, want)
		}
	}
}
