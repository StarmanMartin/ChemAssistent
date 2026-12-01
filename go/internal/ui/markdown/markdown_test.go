package markdown

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type fixture struct {
	Name      string `json:"name"`
	Text      string `json:"text"`
	Markup    string `json:"markup"`
	Checkable string `json:"checkable"`
	Valid     bool   `json:"valid"`
}

func loadCases(t *testing.T) []fixture {
	t.Helper()
	data, err := os.ReadFile("../../../testdata/compat/markdown/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []fixture
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 50 {
		t.Fatalf("only %d cases", len(cases))
	}
	return cases
}

// Every case is Python's output byte for byte (regenerate with go/testdata/compat/make_markdown.py).
func TestMarkupEqualsPython(t *testing.T) {
	for _, c := range loadCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			got := Markup(c.Text)
			if got != c.Markup {
				t.Errorf("markup\n got  %q\n want %q", got, c.Markup)
			}
			if chk := CheckableMarkup(got); chk != c.Checkable {
				t.Errorf("checkable\n got  %q\n want %q", chk, c.Checkable)
			}
		})
	}
}

func TestCheckableLeavesNoAnchor(t *testing.T) {
	got := CheckableMarkup(Markup("[x](https://a.b/c) and [y](http://d.e)"))
	if strings.Contains(got, "<a") || strings.Contains(got, "</a>") {
		t.Errorf("%q", got)
	}
}

func TestEscape(t *testing.T) {
	if got := Escape("a&<>'\"\x01\x7f\n"); got != "a&amp;&lt;&gt;&apos;&quot;&#x1;&#x7f;\n" {
		t.Errorf("%q", got)
	}
}
