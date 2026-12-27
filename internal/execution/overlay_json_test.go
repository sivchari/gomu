package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// The paths are sorted, so that the same overlay is the same file, which the go
// command hashes.
func TestWriteOverlay_Bytes(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "overlay.json")

	err := writeOverlay(path, map[string]string{
		"/z.go":          "/tmp/z.go",
		"/é/<a>&.go":     "/tmp/\u2028.go",
		`C:\dir\"q".go`:  "",
		"/a.go":          "/tmp/a.go",
		"/m/\t\x00 🧬.go": "/tmp/m.go",
	})
	if err != nil {
		t.Fatalf("writeOverlay: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	want := `{"Replace":{"/a.go":"/tmp/a.go","/m/\t\u0000 🧬.go":"/tmp/m.go","/z.go":"/tmp/z.go",` +
		`"/é/\u003ca\u003e\u0026.go":"/tmp/\u2028.go","C:\\dir\\\"q\".go":""}}`
	if string(got) != want {
		t.Errorf("overlay = %s, want %s", got, want)
	}
}

// A directory name may hold any bytes; the overlay is written all the same.
func TestWriteOverlay_InvalidUTF8(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "overlay.json")
	if err := writeOverlay(path, map[string]string{"/d\xff/a.go": "/tmp/a.go", "/d\xfe/a.go": "/tmp/b.go"}); err != nil {
		t.Fatalf("writeOverlay: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var got OverlayConfig
	if err := json.Unmarshal(data, &got); err != nil || !utf8.Valid(data) {
		t.Fatalf("overlay %q: %v", data, err)
	}

	if _, ok := got.Replace["/d\ufffd/a.go"]; !ok {
		t.Errorf("Replace = %v", got.Replace)
	}
}

func TestOverlayMutator_generateOverlayJSON_Bytes(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "overlay.json")
	if err := new(OverlayMutator).generateOverlayJSON("/é/<a>.go", "/tmp/a.go", path); err != nil {
		t.Fatalf("generateOverlayJSON: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	want := "{\n  \"Replace\": {\n    \"/é/\\u003ca\\u003e.go\": \"/tmp/a.go\"\n  }\n}"
	if string(got) != want {
		t.Errorf("overlay = %q, want %q", got, want)
	}
}
