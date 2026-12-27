package gomu

import (
	"bytes"
	"encoding/json"
	"testing"
	"unicode/utf8"
)

// The document of "survivors --json" is read by scripts and agents. It is
// written as is, without the escapes for HTML.
func TestWriteSurvivorsJSON_Bytes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		survivors []Survivor
		want      string
	}{
		"none": {want: "[]\n"},
		"zero and full": {
			survivors: []Survivor{{}, {
				ID: "i", Status: "SURVIVED", File: "é/a.go", Line: 1, Column: 2, Function: "F", Mutator: "m",
				Original: "a<b && c>d", Mutated: "\u2028\u2029\t\x00", Before: "🧬", After: `"\`, Removed: true,
				Change: "c", Missing: "m", CoveredBy: []string{}, Stale: true, Command: "gomu run",
			}, {CoveredBy: []string{"TestB", "TestA"}}},
			want: `[
  {
    "id": "",
    "status": "",
    "file": "",
    "line": 0,
    "column": 0,
    "function": "",
    "mutator": "",
    "original": "",
    "mutated": "",
    "before": "",
    "after": "",
    "removed": false,
    "change": "",
    "missing": "",
    "coveredBy": null,
    "stale": false,
    "command": ""
  },
  {
    "id": "i",
    "status": "SURVIVED",
    "file": "é/a.go",
    "line": 1,
    "column": 2,
    "function": "F",
    "mutator": "m",
    "original": "a<b && c>d",
    "mutated": "\u2028\u2029\t\u0000",
    "before": "🧬",
    "after": "\"\\",
    "removed": true,
    "change": "c",
    "missing": "m",
    "coveredBy": [],
    "stale": true,
    "command": "gomu run"
  },
  {
    "id": "",
    "status": "",
    "file": "",
    "line": 0,
    "column": 0,
    "function": "",
    "mutator": "",
    "original": "",
    "mutated": "",
    "before": "",
    "after": "",
    "removed": false,
    "change": "",
    "missing": "",
    "coveredBy": [
      "TestB",
      "TestA"
    ],
    "stale": false,
    "command": ""
  }
]
`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var b bytes.Buffer
			if err := writeSurvivorsJSON(&b, tc.survivors); err != nil {
				t.Fatalf("writeSurvivorsJSON: %v", err)
			}

			if b.String() != tc.want {
				t.Errorf("got %q, want %q", b.String(), tc.want)
			}
		})
	}
}

// The source of a mutant may hold any bytes; it is listed all the same.
func TestWriteSurvivorsJSON_InvalidUTF8(t *testing.T) {
	t.Parallel()

	var b bytes.Buffer
	if err := writeSurvivorsJSON(&b, []Survivor{{Original: "a\xff\xfeb"}}); err != nil {
		t.Fatalf("writeSurvivorsJSON: %v", err)
	}

	var got []Survivor
	if err := json.Unmarshal(b.Bytes(), &got); err != nil || !utf8.Valid(b.Bytes()) {
		t.Fatalf("%q: %v", b.Bytes(), err)
	}

	if want := "a\ufffd\ufffdb"; len(got) != 1 || got[0].Original != want {
		t.Errorf("got %+v, want the original %q", got, want)
	}
}
