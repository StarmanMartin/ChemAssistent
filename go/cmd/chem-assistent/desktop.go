package main

import (
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tray"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
)

// newDesktop is the app's integration with the desktop (ipc server, top-bar icon, notifications,
// hotkey) acting on this shell's windows; everything the app package calls runs on the GTK thread.
func (s *shell) newDesktop(a *app.App) *app.Desktop {
	return app.NewDesktop(app.DesktopOptions{
		App: a,
		Main: func(fn func()) {
			glib.IdleAdd(func() bool { fn(); return false })
		},
		ShowPrompt:       s.showPrompt,
		NewConversation:  s.newConversation,
		OpenConversation: s.openConversation,
		OpenSettings:     func() { openSettings(s.trayParent(), nil) },
		Quit:             s.quit,
		WindowActive: func() bool {
			return s.win != nil && !s.win.Closed() && s.win.GtkWindow().IsActive()
		},
		StatusIcon: newStatusIcon,
		IconDir:    filepath.Join(paths.StateDir(), "icons"),
		PanelSVG:   ui.PanelIconSVG(), AppSVG: ui.AppIconSVG(),
	})
}

// newStatusIcon is the Windows tray icon (called on the GTK thread; ui.StatusTray).
func newStatusIcon(menu []tray.Item, onActivate func()) (func([]tray.Item), func(), error) {
	t, err := ui.NewStatusTray(ui.StatusTrayOptions{Title: "ChemAssistent", Tooltip: "ChemAssistent: ask Chemotion",
		OnActivate: onActivate, Menu: menu})
	if err != nil {
		return nil, nil, err
	}
	return t.SetMenu, t.Close, nil
}

// newConversation is the tray's "New conversation": with the main window open a new empty tab, else
// the empty conversation view (which grows the window).
func (s *shell) newConversation(empty bool) {
	defer s.followSettings()
	w := s.window()
	if w.Expanded() {
		w.NewTab()
		ui.PresentWindow(w.GtkWindow())
		return
	}
	if empty {
		w.OpenPrompt()
		w.StartEmpty()
		return
	}
	w.OpenPrompt()
}

// openConversation is open_conversation: show a conversation of the history (a job of it ended): its tab
// when it is open, else a new tab (or the window, if there is none).
func (s *shell) openConversation(id string) {
	defer s.followSettings()
	w := s.window()
	if s.app.OpenConversation(id) == app.OpenPresent {
		w.OpenConversation(id)
		return
	}
	if !w.Expanded() {
		w.OpenPrompt() // the window's first conversation grows it from the prompt
	}
	w.Resume(id)
	ui.PresentWindow(w.GtkWindow())
}

// quit is ChemAssistentApp.quit.
func (s *shell) quit() {
	if s.win != nil && !s.win.Closed() {
		s.win.Close()
	}
	gtk.MainQuit()
}

// handleSignals ends the program like the quit menu entry on SIGINT/SIGTERM (app.py signal_add).
func (s *shell) handleSignals() {
	if runtime.GOOS == "windows" {
		return
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ch
		glib.IdleAdd(func() bool { s.quit(); return false })
	}()
}

// logProblem logs a desktop integration that could not start; the app goes on without it.
func logProblem(what string, err error) {
	if err != nil {
		log.Printf("%s: %v", what, err)
	}
}
