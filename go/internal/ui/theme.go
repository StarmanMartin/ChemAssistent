// Package ui is the app's GTK 3 user interface (gotk3). GTK is touched on the main thread
// only: other goroutines go through Run (glib.IdleAdd).
package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// ApplyTheme requests the dark theme variant (like app.py) and loads the app's CSS. Call it
// after gtk.Init.
func ApplyTheme() error {
	if s, err := gtk.SettingsGetDefault(); err == nil {
		_ = s.SetProperty("gtk-application-prefer-dark-theme", true)
	}
	prov, err := gtk.CssProviderNew()
	if err != nil {
		return err
	}
	if err := prov.LoadFromData(css); err != nil {
		return err
	}
	screen, err := gdk.ScreenGetDefault()
	if err != nil {
		return err
	}
	gtk.AddProviderForScreen(screen, prov, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
	return nil
}

// Run calls fn on the GTK main thread (from any goroutine).
func Run(fn func()) {
	glib.IdleAdd(func() bool {
		fn()
		return false
	})
}
