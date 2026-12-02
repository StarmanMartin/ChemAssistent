// Command chem-assistent is the Go port's desktop app (G5 round 2: the assistant window).
//
//	chem-assistent --show        # open the prompt at start (without a tray icon it always does)
//	chem-assistent -shot DIR     # fake app (scripted AI, fake runner, throwaway state): write PNGs of
//	                             # the prompt, the grown window and the model menu into DIR, then exit
//
// TODO (later milestones): settings window (G5 round 3), the second start that sends "show" to the
// running instance (IPC), the tray icon (T8, G6), the global hotkey, libnotify notices for AppEvent
// JobNotice, the real Results panel and the dock (round 3).
//
// GTK runs on the main thread only. Under no desktop run it with `xvfb-run -a -s "-screen 0 1600x1000x24"`.
package main

import (
	"flag"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

func main() {
	show := flag.Bool("show", false, "open the prompt at start")
	shot := flag.String("shot", "", "fake app: write PNGs of the prompt and the grown window into this directory and exit")
	flag.Parse()
	_ = show // without a tray icon the prompt always opens (TODO: tray, IPC "show")

	forceX11()
	gtk.Init(nil)
	if *settingsFlag { // settings_cmd.go: an ordinary window, the settings do not use the dark theme
		runSettings()
		return
	}
	if err := ui.ApplyTheme(); err != nil {
		log.Printf("theme: %v", err)
	}
	if *shot != "" {
		if err := runShot(*shot); err != nil {
			log.Fatal(err)
		}
		return
	}

	a := app.NewApp(app.Deps{LoadOptions: config.Options{MainThread: true}}, func(e app.AppEvent) {
		// TODO: JobNotice -> notification, JobItems -> tray menu.
	})
	a.StartJobs()
	source := eln.NewSource(eln.Options{})
	s := &shell{app: a, source: source, results: func() ui.ResultsSink { return ui.NewResultsView() }}
	s.showPrompt()
	gtk.Main()
	a.Close(5 * time.Second)
	source.Close()                            // not deferred: os.Exit below skips deferred calls
	ui.LayoutSaver.Flush(ui.SaveFlushSeconds) // its goroutine dies with the process
	os.Exit(0)
}

// shell owns the (at most one) window.
type shell struct {
	app *app.App
	win *ui.Window
	// results makes the Results panel (nil = the window's placeholder).
	results func() ui.ResultsSink
	// source is the ELN for the Explorer and the Details panel (nil = "not set up").
	source uilogic.Source
}

func (s *shell) options() ui.Options {
	return ui.Options{
		NewResults:        s.results,
		Source:            s.source,
		Install:           settingsform.ExplorerInstall(),
		OnNewConversation: s.showPrompt,
		OpenSettings:      func() { openSettings(nil) },
		OnResume: func(id string) {
			s.showPrompt()
			s.win.Resume(id)
		},
		OnClosed: func(w *ui.Window) {
			if s.win == w {
				s.win = nil
			}
			// No tray icon yet: the program ends with its window (unless a new one opens right away).
			glib.IdleAdd(func() bool {
				if s.win == nil {
					gtk.MainQuit()
				}
				return false
			})
		},
	}
}

// showPrompt opens the prompt (or brings the open window forward).
func (s *shell) showPrompt() {
	if s.win == nil || s.win.Closed() {
		w, err := ui.NewWindow(s.app, s.options())
		if err != nil {
			log.Fatal(err)
		}
		s.win = w
	}
	if s.win.Expanded() {
		s.win.GtkWindow().Present()
		return
	}
	s.win.OpenPrompt()
}

// forceX11 makes GTK use X11 whenever DISPLAY is set (app.py: Mutter ignores client positioning on
// Wayland), except under WSLg, where an X11 client's blank "hide while typing" cursor hides the pointer
// of every X11 window until `wsl --shutdown`: there the Wayland backend is used. GDK_BACKEND from the
// environment is respected. This also keeps `xvfb-run` runs off a real Wayland desktop.
func forceX11() {
	if runtime.GOOS != "linux" || os.Getenv("GDK_BACKEND") != "" || os.Getenv("DISPLAY") == "" {
		return
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" && os.Getenv("WAYLAND_DISPLAY") != "" {
		return
	}
	os.Setenv("GDK_BACKEND", "x11")
}
