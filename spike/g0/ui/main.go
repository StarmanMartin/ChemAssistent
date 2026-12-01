// Command ui is the G0 round 2 GTK spike: the window behaviors of app.py's
// AssistantWindow in Go with gotk3 (prompt, grow to the work area, a chat with
// Pango markup, a GtkSourceView code card, streaming from a goroutine, a tray
// icon in the GNOME top bar, window screenshots).
package main

import (
	"embed"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

//go:embed assets/*.svg
var assets embed.FS

var startTime = time.Now()

func main() {
	shot := flag.String("shot", "", "write PNGs of the prompt and the grown window to this folder, then exit")
	noTray := flag.Bool("no-tray", false, "do not create the tray icon")
	trayFor := flag.Duration("tray-for", 0, "quit after this long (0: run until Escape/Quit; the demo always quits in -shot mode)")
	probe := flag.Bool("probe", false, "print window state/geometry facts while running (used for the report)")
	autoGrow := flag.String("type", "", "type this text into the prompt and submit it after 1 s (demo/test driver)")
	hidden := flag.Bool("hidden", false, "start with only the tray icon (the prompt opens from its menu)")
	flag.Parse()

	forceX11()
	gtk.Init(nil)
	applyTheme()

	app := newApp(*probe)
	if !*noTray {
		app.startTray()
	}
	if !*hidden {
		app.showPrompt()
	}

	switch {
	case *shot != "":
		app.runShots(*shot)
	case *autoGrow != "":
		glib.TimeoutAdd(1000, func() bool { app.win.typeAndSubmit(*autoGrow); return false })
	}
	if *trayFor > 0 {
		glib.TimeoutAdd(uint(trayFor.Milliseconds()), func() bool { app.quit(); return false })
	}
	gtk.Main()
	app.stopTray()
	if *probe {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		fmt.Fprintf(os.Stderr, "exit after %v, go heap %d KiB\n", time.Since(startTime).Round(time.Millisecond), m.HeapAlloc/1024)
	}
}

// forceX11 is app.py's display rule: GDK_BACKEND=x11 whenever DISPLAY is set
// (Mutter ignores client positioning on Wayland), except under WSLg, where the
// X11 pointer vanishes and the Wayland backend is used instead.
func forceX11() {
	wslg := os.Getenv("WSL_DISTRO_NAME") != "" && os.Getenv("WAYLAND_DISPLAY") != ""
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") != "" && !wslg {
		os.Setenv("GDK_BACKEND", "x11")
	}
}

func isWayland(displayType string) bool { return strings.Contains(displayType, "Wayland") }
