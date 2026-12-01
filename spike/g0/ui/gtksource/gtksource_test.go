package gtksource

import (
	"os"
	"slices"
	"testing"

	"github.com/gotk3/gotk3/gtk"
)

func TestBufferAndView(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("needs a display")
	}
	gtk.Init(nil)
	buf := NewBuffer()
	if !buf.SetLanguage("python") {
		t.Fatal("python language missing")
	}
	if buf.SetLanguage("no-such-language") {
		t.Fatal("unknown language must return false")
	}
	if !buf.SetStyleScheme("oblivion") {
		t.Fatal("oblivion scheme missing")
	}
	buf.SetText("x = 1\nprint(x)\n")
	if got := buf.Text(); got != "x = 1\nprint(x)\n" {
		t.Fatalf("text %q", got)
	}
	v := NewView(buf)
	v.SetEditable(false)
	if v.GetEditable() {
		t.Fatal("editable")
	}
	if v.Buffer().Text() != buf.Text() {
		t.Fatal("view buffer differs")
	}
	if !slices.Contains(Languages(), "python") || len(StyleSchemes()) == 0 {
		t.Fatalf("lists: %v %v", Languages()[:3], StyleSchemes())
	}
}
