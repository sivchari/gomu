package ci

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

const (
	// ownTokenEnv is written out, not taken from TokenEnv: the action and the
	// README name the variable too, so renaming it must fail a test.
	ownTokenEnv = "GOMU_GITHUB_TOKEN"

	// atStartEnv makes TestHideToken_AtStartHelper look at its process.
	atStartEnv = "GOMU_TEST_TOKEN_AT_START"
)

// requireUnlocked fails the test where an earlier call left the lock of the kept
// token held, which would block the next call forever.
func requireUnlocked(t *testing.T) {
	t.Helper()

	if !hidden.TryLock() {
		t.Fatal("the lock of the kept token is still held")
	}

	hidden.Unlock()
}

// keepToken puts the kept token back after the test.
func keepToken(t *testing.T) {
	t.Helper()
	requireUnlocked(t)

	kept := hidden.token

	t.Cleanup(func() {
		requireUnlocked(t)

		hidden.token = kept
	})
}

// The token has to be gone before the program runs anything, which only a new
// process can show.
func TestHideToken_AtStart(t *testing.T) {
	t.Parallel()

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestHideToken_AtStartHelper$", "-test.v", "-test.count=1")

	cmd.Env = append(os.Environ(), atStartEnv+"=1", ownTokenEnv+"=for-gomu")

	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestHideToken_AtStartHelper") {
		t.Errorf("a process started with the token: %v\n%s", err, out)
	}
}

// TestHideToken_AtStartHelper checks the process TestHideToken_AtStart starts,
// and nothing otherwise.
func TestHideToken_AtStartHelper(t *testing.T) {
	if os.Getenv(atStartEnv) == "" {
		return
	}

	// Nothing has called HideToken here but what ran before the tests.
	if _, ok := os.LookupEnv(ownTokenEnv); ok {
		t.Errorf("%s is still in the environment", ownTokenEnv)
	}

	requireUnlocked(t)

	if HideToken() != "for-gomu" {
		t.Error("the value was not kept")
	}
}

func TestHideToken_KeepsTheLastValueSet(t *testing.T) {
	keepToken(t)

	// The steps build on one another. Failures do not print the returned value,
	// which could be a real token.
	steps := []struct {
		name string
		set  bool
		env  string
		want string
	}{
		{name: "set", set: true, env: "first", want: "first"},
		{name: "kept once the variable is gone", want: "first"},
		{name: "replaced by a later value", set: true, env: "second", want: "second"},
		{name: "replaced by an empty one", set: true, env: "", want: ""},
		{name: "stays empty", want: ""},
	}

	for _, step := range steps {
		if step.set {
			t.Setenv(ownTokenEnv, step.env)
		}

		requireUnlocked(t)

		if HideToken() != step.want {
			t.Errorf("%s: HideToken() did not return %q", step.name, step.want)
		}

		if _, ok := os.LookupEnv(ownTokenEnv); ok {
			t.Errorf("%s: %s is still in the environment", step.name, ownTokenEnv)
		}
	}
}

func TestToken_PrefersTheTokenOfGomu(t *testing.T) {
	tests := []struct {
		name   string
		own    string
		shared string
		want   string
	}{
		{name: "its own comes first", own: "for-gomu", shared: "users-own", want: "for-gomu"},
		{name: "GITHUB_TOKEN without it", shared: "users-own", want: "users-own"},
		{name: "its own alone", own: "for-gomu", want: "for-gomu"},
		{name: "neither"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keepToken(t)
			t.Setenv(ownTokenEnv, tt.own)
			t.Setenv("GITHUB_TOKEN", tt.shared)

			// The second call no longer finds the variable of gomu.
			for call := 1; call <= 2; call++ {
				requireUnlocked(t)

				if Token() != tt.want {
					t.Errorf("call %d: Token() did not return %q", call, tt.want)
				}
			}
		})
	}
}
