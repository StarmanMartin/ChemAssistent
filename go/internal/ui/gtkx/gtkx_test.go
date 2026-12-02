package gtkx

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/markdown"
)

// Pango validation needs no display.
func TestValidMarkup(t *testing.T) {
	if err := ValidMarkup("<b>x</b>"); err != nil {
		t.Fatal(err)
	}
	if err := ValidMarkup("<b>x"); err == nil {
		t.Fatal("unclosed tag must be rejected")
	}
	if err := ValidMarkup(`<a href="https://x.org">x</a>`); err == nil {
		t.Fatal("plain Pango does not know <a>")
	}
}

// What set_markdown() decides: Python recorded whether Pango accepts the checkable markup.
func TestValidMarkupAgreesWithPython(t *testing.T) {
	data, err := os.ReadFile("../../../testdata/compat/markdown/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text string
		Valid      bool
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		err := ValidMarkup(markdown.CheckableMarkup(markdown.Markup(c.Text)))
		if (err == nil) != c.Valid {
			t.Errorf("%s: Go %v, Python valid=%v", c.Name, err, c.Valid)
		}
	}
}

func TestSVGToPNGRejectsEmpty(t *testing.T) {
	if _, err := SVGToPNG(nil, 16); err == nil {
		t.Fatal("empty SVG must fail")
	}
}
