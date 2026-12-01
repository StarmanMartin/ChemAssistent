package main

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
)

const css = `
.popup-window { background: #1f2124; border: 1px solid #44474d; border-radius: 10px; }
.prompt-box { padding: 14px; }
.prompt-title { color: #ffffff; font-size: 15px; font-weight: bold; }
.prompt-entry { background: #2a2c30; color: #ffffff; border-radius: 8px; padding: 8px; min-height: 28px; }
.hint { color: #9aa0a6; font-size: 11px; }
.chat-input text { background: #2a2c30; color: #ffffff; }
.bubble-user { background: #2f4a63; color: #ffffff; border-radius: 10px; padding: 8px 12px; }
.bubble-assistant { background: #2a2c30; color: #e6e6e6; border-radius: 10px; padding: 8px 12px; }
.card { background: #26282c; border-radius: 10px; padding: 10px; }
.card-title { color: #ffffff; font-weight: bold; }
.panel-title { color: #9aa0a6; font-size: 11px; font-weight: bold; padding: 6px 10px; }
.code-view text { background: #1b1c1f; color: #e6e6e6; }
.status { color: #9aa0a6; font-size: 11px; }
`

// applyTheme requests the dark theme variant (app.py does the same) and loads
// the app's CSS.
func applyTheme() {
	if s, err := gtk.SettingsGetDefault(); err == nil {
		s.SetProperty("gtk-application-prefer-dark-theme", true)
	}
	prov, err := gtk.CssProviderNew()
	if err != nil {
		return
	}
	if err := prov.LoadFromData(css); err != nil {
		return
	}
	if screen, err := gdk.ScreenGetDefault(); err == nil {
		gtk.AddProviderForScreen(screen, prov, gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
	}
}
