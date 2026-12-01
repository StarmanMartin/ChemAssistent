package main

import (
	"flag"
	"log"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
)

// settingsFlag: `chem-assistent --settings` opens the settings window only (the Start-menu entry
// "ChemAssistent Settings"); from the running app the window's "Open settings" actions use openSettings.
var settingsFlag = flag.Bool("settings", false, "open the settings window")

// settingsWindow is the one open settings window of this process (nil when none).
var settingsWindow *ui.SettingsWindow

// openSettings opens the settings window, or brings the open one forward. onClosed runs when it is
// closed (the standalone settings quit the main loop).
func openSettings(onClosed func()) {
	if settingsWindow != nil && !settingsWindow.Closed() {
		settingsWindow.GtkWindow().Present()
		return
	}
	w, err := ui.NewSettingsWindow(ui.SettingsOptions{OnClosed: func() {
		settingsWindow = nil
		if onClosed != nil {
			onClosed()
		}
	}})
	if err != nil {
		log.Printf("settings: %v", err)
		return
	}
	settingsWindow = w
	w.Show()
}

// runSettings is the standalone settings: GTK is initialised, the process ends with the window.
func runSettings() {
	openSettings(gtk.MainQuit)
	if settingsWindow != nil {
		gtk.Main()
	}
}
