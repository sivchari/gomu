package report

import "testing"

func TestCodeSpan(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"":             "` `",
		"a < b | @x":   "`a < b | @x`",
		"`raw`":        "`` `raw` ``",
		"a ``b`` c":    "``` a ``b`` c ```",
		"x`y``z`":      "``` x`y``z` ```",
		"</details> *": "`</details> *`",
	} {
		if got := CodeSpan(in); got != want {
			t.Errorf("CodeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}
