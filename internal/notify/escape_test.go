package notify

import "testing"

func TestEscapeMarkup(t *testing.T) {
	cases := map[string]string{
		"plain name":     "plain name",
		"<b>bold</b>":    "&lt;b&gt;bold&lt;/b&gt;",
		"a & b":          "a &amp; b",
		"&#x202e;hidden": "&amp;#x202e;hidden",
	}
	for in, want := range cases {
		if got := escapeMarkup(in); got != want {
			t.Errorf("escapeMarkup(%q) = %q, want %q", in, got, want)
		}
	}
}
