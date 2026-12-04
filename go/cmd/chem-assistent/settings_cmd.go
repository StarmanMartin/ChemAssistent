package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/cliagent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey/gnome"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// settingsFlag: `chem-assistent --settings` opens the settings window only (the Start-menu entry
// "ChemAssistent Settings"); from the running app the window's "Open settings" actions use openSettings.
var settingsFlag = flag.Bool("settings", false, "open the settings window")

// settingsWindow is the one open settings window of this process (nil when none).
var settingsWindow *ui.SettingsWindow

// openSettings opens the settings window, or brings the open one forward, above parent (the app's
// window it was opened from; nil = none, e.g. the standalone settings). onClosed runs when it is
// closed (the standalone settings quit the main loop).
func openSettings(parent *gtk.Window, onClosed func()) {
	if settingsWindow != nil && !settingsWindow.Closed() {
		settingsWindow.Raise(parent)
		return
	}
	w, err := ui.NewSettingsWindow(ui.SettingsOptions{OnClosed: func() {
		settingsWindow = nil
		if onClosed != nil {
			onClosed()
		}
	}, OnSaved: func(v *settingsform.Values) string { return registerSavedHotkey(v.Hotkey) }})
	if err != nil {
		log.Printf("settings: %v", err)
		return
	}
	settingsWindow = w
	w.SetParent(parent)
	w.Show()
}

// registerSavedHotkey is settings._save_done's register_gnome: the GNOME shortcut follows the saved
// hotkey at once, the app needs no restart (Windows: RegisterHotKey at the app's start only). It
// returns the problem to show ("" = fine).
func registerSavedHotkey(accelerator string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	problem, err := gnome.Register(strings.TrimSpace(accelerator), hotkey.Command(exe))
	if err != nil {
		return fmt.Sprintf("Could not set the GNOME shortcut: %v", err)
	}
	return problem
}

// runSettings is the standalone settings: GTK is initialised, the process ends with the window.
func runSettings() {
	// The Check button of Claude Code / Codex (main installs it with the agents; this path returns earlier).
	settingsform.CheckCLI = cliagent.CheckCommand
	openSettings(nil, gtk.MainQuit)
	if settingsWindow != nil {
		gtk.Main()
	}
}

// settingsParent is the shell's visible window (prompt or main window), nil when none is shown: the
// settings open above it.
func (s *shell) settingsParent() *gtk.Window {
	if s.win == nil || s.win.Closed() || !s.win.GtkWindow().GetVisible() {
		return nil
	}
	return s.win.GtkWindow()
}

// trayParent is settingsParent for the tray's "Settings": the active window, or the small prompt when it
// is shown on the workspace the user sees (it keeps above, so the settings must be transient for it to
// appear in front); never a window on another workspace (the window manager puts a transient on its
// parent's workspace and presenting it would switch there).
func (s *shell) trayParent() *gtk.Window {
	parent := s.settingsParent()
	if parent == nil {
		return nil
	}
	if parent.IsActive() {
		return parent
	}
	if !s.win.Expanded() {
		if gw, err := parent.GetWindow(); err == nil && gtkx.OnCurrentDesktop(gw) {
			return parent
		}
	}
	return nil
}

// settingsReparenter is what followSettings needs of the settings window.
type settingsReparenter interface {
	Closed() bool
	SetParent(*gtk.Window)
}

// followSettings: the prompt or the main window was shown or presented while the settings are open: they
// become transient for it, so the window manager keeps them above it (no present, no focus change). No
// visible window leaves them as they are.
func (s *shell) followSettings() {
	if settingsWindow == nil {
		return
	}
	followParent(settingsWindow, s.settingsParent())
}

func followParent(sw settingsReparenter, parent *gtk.Window) {
	if parent == nil || sw.Closed() {
		return
	}
	sw.SetParent(parent)
}
