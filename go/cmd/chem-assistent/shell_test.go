package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeeln"
)

func shellPump(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// The shell's entry points of the tray, the hotkey and the job notifications (T31): without a main window
// the prompt, with it a new tab; a conversation that is open is selected, any other opens in a new tab.
func TestShellOpensTabsInTheMainWindow(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") == "" {
		t.Skip("set CHEMASSISTENT_GTK_TESTS=1 with a virtual display (xvfb-run)")
	}
	if d := os.Getenv("DISPLAY"); d == "" || strings.HasPrefix(d, ":0") || strings.HasPrefix(d, ":1") {
		t.Skip("the GTK tests run only under xvfb-run, not on a desktop display")
	}
	os.Setenv("GDK_BACKEND", "x11")
	os.Unsetenv("WAYLAND_DISPLAY")
	gtk.Init(nil)
	if err := ui.ApplyTheme(); err != nil {
		t.Fatal(err)
	}
	env, err := fakeapp.New(t.TempDir(), t.Setenv, fakeai.Turn{Content: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	if err := env.SeedHistory("dddd4444", "An old chat", "Q", "A"); err != nil {
		t.Fatal(err)
	}
	s := &shell{app: env.App, source: fakeeln.New()}

	s.showPrompt() // no window: the small prompt
	if s.win == nil || s.win.Expanded() {
		t.Fatal("the prompt must open")
	}
	s.win.StartEmpty()
	shellPump(t, "the main window", func() bool { return s.win.Expanded() && len(s.win.Tabs()) == 1 })

	s.showPrompt() // with the window open: a new tab
	shellPump(t, "the second tab", func() bool { return len(s.win.Tabs()) == 2 })
	s.newConversation(true)
	shellPump(t, "the third tab", func() bool { return len(s.win.Tabs()) == 3 })

	first := s.win.Tabs()[0]
	s.openConversation(first.Conversation().ID()) // open: its tab is selected
	if len(s.win.Tabs()) != 3 || s.win.Active() != first {
		t.Fatalf("tabs %d, first selected %v", len(s.win.Tabs()), s.win.Active() == first)
	}
	s.openConversation("dddd4444") // not open: a new tab
	shellPump(t, "the tab of the history", func() bool { return len(s.win.Tabs()) == 4 })
	if s.app.Current() != s.win.Active().Conversation() || s.app.OpenConversation("dddd4444") != app.OpenPresent {
		t.Error("the new tab is the active conversation")
	}

	win := s.win
	s.win.Close() // closes every conversation (quit() is this plus gtk.MainQuit)
	if !win.Closed() || len(env.App.Conversations()) != 0 {
		t.Errorf("closed %v, open %d", win.Closed(), len(env.App.Conversations()))
	}
}

type fakeSettings struct {
	closed bool
	parent *gtk.Window
	calls  int
}

func (f *fakeSettings) Closed() bool            { return f.closed }
func (f *fakeSettings) SetParent(p *gtk.Window) { f.parent, f.calls = p, f.calls+1 }

// G13: the tray's Settings open above the small prompt even when it is not the active window, and the
// settings follow the prompt or main window that is shown while they are open.
func TestSettingsAboveThePromptAndFollowingIt(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") == "" {
		t.Skip("set CHEMASSISTENT_GTK_TESTS=1 with a virtual display (xvfb-run)")
	}
	if d := os.Getenv("DISPLAY"); d == "" || strings.HasPrefix(d, ":0") || strings.HasPrefix(d, ":1") {
		t.Skip("the GTK tests run only under xvfb-run, not on a desktop display")
	}
	os.Setenv("GDK_BACKEND", "x11")
	os.Unsetenv("WAYLAND_DISPLAY")
	gtk.Init(nil)
	if err := ui.ApplyTheme(); err != nil {
		t.Fatal(err)
	}
	env, err := fakeapp.New(t.TempDir(), t.Setenv, fakeai.Turn{Content: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	defer env.Close()
	s := &shell{app: env.App, source: fakeeln.New()}
	if s.trayParent() != nil {
		t.Fatal("a parent without a window")
	}
	s.showPrompt()
	shellPump(t, "the prompt", func() bool { return s.win.GtkWindow().GetVisible() })
	if s.win.Expanded() {
		t.Fatal("the prompt is not the main window")
	}
	if p := s.trayParent(); p == nil || p.Native() != s.win.GtkWindow().Native() {
		t.Fatalf("tray parent %v, want the visible prompt (active: %v)", p, s.win.GtkWindow().IsActive())
	}
	// followSettings: the open settings become transient for the shown window; closed ones are left alone.
	fake := &fakeSettings{}
	followParent(fake, s.settingsParent())
	if fake.calls != 1 || fake.parent == nil || fake.parent.Native() != s.win.GtkWindow().Native() {
		t.Errorf("settings not re-parented: %+v", fake)
	}
	fake.closed = true
	followParent(fake, s.settingsParent())
	followParent(&fakeSettings{}, nil)
	if fake.calls != 1 {
		t.Error("a closed settings window was re-parented")
	}
	// The main window: only while it is the active one.
	s.win.StartEmpty()
	shellPump(t, "the main window", func() bool { return s.win.Expanded() && len(s.win.Tabs()) == 1 })
	if p := s.trayParent(); p != nil && !p.IsActive() {
		t.Error("an inactive main window is a tray parent")
	}
	s.win.Close()
}
