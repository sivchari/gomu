// Package jsonopt holds the options with which gomu writes and reads JSON.
//
// They are the places where the defaults of encoding/json/v2 are not what gomu
// has to do: what it writes is read by scripts and by later runs, and what it
// reads it has not all written.
package jsonopt

import (
	gojson "github.com/goccy/go-json"
	"github.com/goccy/go-json/jsontext"
	"github.com/goccy/go-json/v2"
)

// Write keeps the documents of gomu as they were when encoding/json wrote them.
var Write = json.JoinOptions(
	// The same run writes the same bytes, and the go command hashes overlays.
	json.Deterministic(true),
	// Readers of the documents have always seen null.
	json.FormatNilSliceAsNull(true),
	json.FormatNilMapAsNull(true),
	gojson.FormatDurationAsNano(true),
	// A mutant of a string literal, the output of a test and a file name may
	// hold any bytes, and no result is lost over that. Two names may then be
	// the same once their invalid bytes are replaced.
	jsontext.AllowInvalidUTF8(true),
	jsontext.AllowDuplicateNames(true),
	// A document may end up inside a page or a script.
	jsontext.EscapeForHTML(true),
	jsontext.EscapeForJS(true),
)

// Read takes input as tolerantly as encoding/json does.
var Read = json.JoinOptions(
	jsontext.AllowInvalidUTF8(true),
	jsontext.AllowDuplicateNames(true),
	json.MatchCaseInsensitiveNames(true),
	gojson.MatchCaseSensitiveDelimiter(true),
	gojson.FormatDurationAsNano(true),
)
