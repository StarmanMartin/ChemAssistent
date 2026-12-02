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
		OpenSettings:     func() { openSettings(nil) },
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

// newConversation is ChemAssistentApp.new_conversation: close the open conversation; then the small
// prompt, or with empty the empty conversation view.
func (s *shell) newConversation(empty bool) {
	if s.win != nil && !s.win.Closed() {
		s.win.Close() // OnClosed forgets it
	}
	s.showPrompt()
	if empty && s.win != nil {
		s.win.StartEmpty()
	}
}

// openConversation is open_conversation: continue a conversation from the history (a job of it ended).
func (s *shell) openConversation(id string) {
	switch s.app.OpenConversation(id) {
	case app.OpenPresent, app.OpenAsk:
		if s.win != nil && !s.win.Closed() {
			s.win.GtkWindow().Present() // the "Switch to it" note is in its chat
		}
	default:
		if s.win != nil && !s.win.Closed() {
			s.win.Close()
		}
		s.showPrompt()
		s.win.Resume(id)
	}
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
