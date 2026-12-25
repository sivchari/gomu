package compilecheck

import (
	"os"
	"testing"

	"github.com/sivchari/gomu/internal/testenv"
)

func TestMain(m *testing.M) {
	testenv.ShareBuilds()
	os.Exit(m.Run())
}
