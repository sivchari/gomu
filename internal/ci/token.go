package ci

import (
	"os"
	"sync"
)

// TokenEnv names the variable that holds a GitHub token meant for gomu alone.
const TokenEnv = "GOMU_GITHUB_TOKEN"

var hidden struct {
	sync.Mutex
	token string
}

// The token leaves the environment as the program starts, so that no process
// started later inherits it, however it is started. Filtering the environment
// of each command instead would miss the next one added.
func init() {
	HideToken()
}

// HideToken removes TokenEnv from the environment of the process and returns
// its value, which is kept for later calls. A variable set since the last call
// replaces the kept value, also when it is empty.
func HideToken() string {
	hidden.Lock()
	defer hidden.Unlock()

	if token, ok := os.LookupEnv(TokenEnv); ok {
		hidden.token = token
		// Unsetenv has no error to report for a valid name.
		_ = os.Unsetenv(TokenEnv)
	}

	return hidden.token
}

// Token returns the token to call GitHub with: that of TokenEnv, else
// GITHUB_TOKEN, or "" without either.
func Token() string {
	if token := HideToken(); token != "" {
		return token
	}

	return os.Getenv("GITHUB_TOKEN")
}
