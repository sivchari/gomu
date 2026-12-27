package analysis

import (
	"bytes"
	"os"
	"os/exec"
	"testing"

	"github.com/sivchari/gomu/internal/testenv"
)

// otherToolchain names the go command that the test binary, run by the name of
// one, asks and answers for as a go command of another version.
const otherToolchain = "GOMU_TEST_OTHER_TOOLCHAIN"

func TestMain(m *testing.M) {
	if goCommand := os.Getenv(otherToolchain); goCommand != "" {
		cmd := exec.Command(goCommand, os.Args[1:]...)
		cmd.Stderr = os.Stderr

		out, err := cmd.Output()
		_, _ = os.Stdout.Write(bytes.Replace(out, []byte(`"GOVERSION": "`), []byte(`"GOVERSION": "other-`), 1))

		if err != nil {
			os.Exit(1)
		}

		os.Exit(0)
	}

	testenv.ShareBuilds()
	os.Exit(m.Run())
}
