package analysis

import (
	"os"
	"path/filepath"
)

// FindModuleRoot returns the nearest directory at or above dir that holds a
// go.mod file, or "" when there is none.
func FindModuleRoot(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}

	for {
		if info, err := os.Stat(filepath.Join(abs, "go.mod")); err == nil && !info.IsDir() {
			return abs
		}

		parent := filepath.Dir(abs)
		if parent == abs {
			return ""
		}

		abs = parent
	}
}
