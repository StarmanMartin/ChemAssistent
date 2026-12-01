package ui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/docklayout"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeeln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// walk calls f for w and every widget below it (concrete types).
func walk(w gtk.IWidget, f func(gtk.IWidget)) {
	if w == nil {
		return
	}
	f(w)
	if c, ok := w.(interface{ GetChildren() *glib.List }); ok {
		c.GetChildren().Foreach(func(item any) {
			if widget, ok := item.(*gtk.Widget); ok {
				if concrete, err := widget.Cast(); err == nil {
					walk(concrete, f)
				}
			}
		})
	}
}

func labelTexts(w gtk.IWidget) []string {
	var out []string
	walk(w, func(x gtk.IWidget) {
		switch v := x.(type) {
		case *gtk.Label:
			if t, err := v.GetText(); err == nil && t != "" {
				out = append(out, t)
			}
		case *gtk.Button:
			if t, err := v.GetLabel(); err == nil && t != "" {
				out = append(out, "["+t+"]")
			}
		}
	})
	return out
}

func hasText(w gtk.IWidget, sub string) bool {
	for _, t := range labelTexts(w) {
		if strings.Contains(t, sub) {
			return true
		}
	}
	return false
}

func findButton(w gtk.IWidget, label string) *gtk.Button {
	var found *gtk.Button
	walk(w, func(x gtk.IWidget) {
		if b, ok := x.(*gtk.Button); ok && found == nil {
			if t, _ := b.GetLabel(); t == label {
				found = b
			}
		}
	})
	return found
}

func findButtonTip(w gtk.IWidget, tip string) *gtk.Button {
	var found *gtk.Button
	walk(w, func(x gtk.IWidget) {
		if b, ok := x.(*gtk.Button); ok && found == nil {
			if t, _ := b.GetTooltipText(); t == tip {
				found = b
			}
		}
	})
	return found
}

func findExpanders(w gtk.IWidget) []*gtk.Expander {
	var out []*gtk.Expander
	walk(w, func(x gtk.IWidget) {
		if e, ok := x.(*gtk.Expander); ok {
			out = append(out, e)
		}
	})
	return out
}

// click presses a button the way a user does.
func click(b *gtk.Button) { b.Clicked() }

// layoutRecorder is a SettingSaver that records what would be written.
type layoutRecorder struct {
	mu     sync.Mutex
	values []any
	saver  *uilogic.SettingSaver
}

func newLayoutRecorder() *layoutRecorder {
	r := &layoutRecorder{}
	r.saver = uilogic.NewSettingSaver("dock_layout", func(key string, value any) error {
		r.mu.Lock()
		r.values = append(r.values, value)
		r.mu.Unlock()
		return nil
	})
	return r
}

func (r *layoutRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.values)
}

// panelWindow is a Window with a fake ELN, a recording layout saver and a fixed saved layout.
type panelWindow struct {
	*Window
	env   *fakeapp.Env
	eln   *fakeeln.Fake
	saved *layoutRecorder
}

func newPanelWindow(t *testing.T, saved any, script ...fakeai.Turn) *panelWindow {
	t.Helper()
	gtkTest(t)
	env, err := fakeapp.New(t.TempDir(), t.Setenv, script...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	pw := &panelWindow{env: env, eln: fakeeln.New(), saved: newLayoutRecorder()}
	w, err := NewWindow(env.App, Options{Source: pw.eln, LayoutSaver: pw.saved.saver, LoadLayout: func() any { return saved }})
	if err != nil {
		t.Fatal(err)
	}
	pw.Window = w
	t.Cleanup(func() {
		if !w.Closed() {
			w.Close()
		}
	})
	return pw
}

// startEmpty opens the prompt, starts an empty conversation and waits for the grown window.
func (pw *panelWindow) startEmpty(t *testing.T) {
	t.Helper()
	pw.OpenPrompt()
	pumpFor(100 * time.Millisecond)
	pw.StartEmpty()
	pumpUntil(t, "the conversation page", func() bool { return pw.Expanded() && pw.Dock() != nil })
	pumpFor(700 * time.Millisecond) // grow, size-allocate, the 60/300 ms re-apply
}

func shotDir(t *testing.T) string {
	dir := os.Getenv("CHEMASSISTENT_SHOT_DIR")
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func (pw *panelWindow) shot(t *testing.T, name string) {
	t.Helper()
	dir := shotDir(t)
	if dir == "" {
		return
	}
	pumpFor(300 * time.Millisecond)
	path := filepath.Join(dir, name+".png")
	if err := pw.Screenshot(path); err != nil {
		t.Fatal(err)
	}
	t.Log("screenshot", path)
}

func defaultPanelsLayout() docklayout.Layout { return docklayout.Default(Panels) }
