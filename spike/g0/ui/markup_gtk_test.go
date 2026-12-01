package main

import (
	"testing"

	"chemassistent-spike/ui/gtkx"
)

// Pango validation needs no display: every markup we generate must parse.
func TestMarkupValidWithPango(t *testing.T) {
	if err := gtkx.ValidMarkup("<b>x</b>"); err != nil {
		t.Fatal(err)
	}
	if err := gtkx.ValidMarkup("<b>x"); err == nil {
		t.Fatal("unclosed tag must be rejected")
	}
	for _, c := range []string{fakeAnswer, "a & b < c", "`x<y`", "| a |\n|--|\n| <b> |"} {
		if err := gtkx.ValidMarkup(labelMarkupForCheck(MarkdownMarkup(c))); err != nil {
			t.Errorf("%q: %v\n%s", c, err, MarkdownMarkup(c))
		}
	}
}
