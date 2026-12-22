package results

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	toolOnce    sync.Once
	toolVersion string
)

// ToolVersion identifies the gomu that runs, so that results written by
// another gomu are not trusted: it can mutate and judge differently. A build
// that carries no version of its own (go run, go test, an uncommitted
// checkout) is identified by the hash of its executable.
func ToolVersion() string {
	toolOnce.Do(func() { toolVersion = readToolVersion() })

	return toolVersion
}

func readToolVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return executableHash()
	}

	parts := []string{info.Main.Path + "@" + info.Main.Version}
	revision, modified := "", false

	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}

	if revision != "" {
		parts = append(parts, revision)
	}

	if revision == "" || modified || info.Main.Version == "" || info.Main.Version == "(devel)" {
		parts = append(parts, executableHash())
	}

	return strings.Join(parts, " ")
}

// unknownVersion names a gomu that cannot be identified. It differs from run
// to run, so that nothing stored by or for it is reused.
func unknownVersion() string {
	return "unknown-" + strconv.FormatInt(time.Now().UnixNano(), 10)
}

// executableHash returns the hash of the running executable.
func executableHash() string {
	path, err := os.Executable()
	if err != nil {
		return unknownVersion()
	}

	f, err := os.Open(path)
	if err != nil {
		return unknownVersion()
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return unknownVersion()
	}

	return hex.EncodeToString(h.Sum(nil))
}
