package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"chemassistent-spike/ui/gtkx"

	"fyne.io/systray"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// App is the process: the (at most one) window and the tray icon.
type App struct {
	win       *Window
	probe     bool
	trayEnd   func()
	trayState string
}

func newApp(probe bool) *App { return &App{probe: probe} }

func (a *App) logf(format string, args ...any) {
	if a.probe {
		fmt.Fprintf(os.Stderr, "[%7.1f ms] %s\n", float64(time.Since(startTime).Microseconds())/1000, fmt.Sprintf(format, args...))
	}
}

// showPrompt opens the prompt, or brings the existing window forward. Main thread.
func (a *App) showPrompt() {
	if a.win == nil || a.win.closed {
		a.win = newWindow(a)
	}
	a.win.present()
}

func (a *App) quit() {
	if a.win != nil && !a.win.closed {
		a.win.w.Destroy()
	}
	gtk.MainQuit()
}

// windowClosed: with a tray icon the app stays, else the demo ends.
func (a *App) windowClosed() {
	if a.trayEnd == nil {
		gtk.MainQuit()
	}
}

// startTray shows the icon in the GNOME top bar (StatusNotifierItem over D-Bus,
// fyne.io/systray). systray runs its D-Bus loop in its own goroutines, GTK keeps
// the main thread; menu clicks arrive on goroutines and are handed over with
// glib.IdleAdd.
func (a *App) startTray() {
	svg, _ := assets.ReadFile("assets/chem-assistent-panel.svg")
	png, err := gtkx.SVGToPNG(svg, 64) // pure data conversion, no display needed
	if err != nil {
		a.logf("tray icon: %v", err)
	}
	ask := func() { glib.IdleAdd(a.showPrompt) }
	start, end := systray.RunWithExternalLoop(func() {
		if png != nil {
			systray.SetIcon(png)
		}
		systray.SetTitle("ChemAssistent")
		systray.SetTooltip("ChemAssistent")
		item := systray.AddMenuItem("Ask Chemotion…", "Open the prompt")
		quit := systray.AddMenuItem("Quit", "")
		systray.SetOnTapped(ask)
		systray.SetOnSecondaryTapped(ask) // the GNOME AppIndicator extension sends middle click as SecondaryActivate
		go func() {
			for {
				select {
				case <-item.ClickedCh:
					ask()
				case <-quit.ClickedCh:
					glib.IdleAdd(a.quit)
					return
				}
			}
		}()
	}, nil)
	a.trayEnd = end
	start()
}

// stopTray removes the icon (the process exits right after).
func (a *App) stopTray() {
	if a.trayEnd != nil {
		a.trayEnd()
		a.trayEnd = nil
	}
}

// runShots drives the demo for -shot: type, screenshot the prompt, submit,
// screenshot the grown window, quit.
func (a *App) runShots(dir string) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		a.quit()
		return
	}
	shoot := func(name string) {
		path := filepath.Join(dir, name)
		gw, err := a.win.w.GetWindow()
		if err != nil {
			fmt.Fprintln(os.Stderr, "shot:", err)
			return
		}
		if err := gtkx.WindowPNG(gw, path); err != nil {
			fmt.Fprintln(os.Stderr, "shot:", err)
			return
		}
		fmt.Println("wrote", path)
	}
	after := func(ms uint, f func()) { glib.TimeoutAdd(ms, func() bool { f(); return false }) }
	after(800, func() {
		a.win.entry.SetText("Show me the collections of the CO2 reduction project and plot the yields")
	})
	after(1400, func() { shoot("prompt.png") })
	after(1800, func() { a.win.submit() })
	// The fake answer streams for ~3 s once the window has grown.
	after(7000, func() { shoot("grown.png") })
	after(7600, func() { a.quit() })
}
