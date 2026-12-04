// Command chem-assistent is the Go port's desktop app.
//
//	chem-assistent --show        # open the prompt at start (without a top-bar icon it always does)
//	chem-assistent --settings    # the settings window only
//	chem-assistent -shot DIR     # fake app (scripted AI, fake runner, throwaway state): write PNGs of
//	                             # the prompt, the grown window and the model menu into DIR, then exit
//	chem-assistent hotkey        # what the GNOME shortcut runs: tell the running app (hotkey.py)
//	chem-assistent hotkey --unregister   # (also --unregister-hotkey) remove the GNOME shortcut
//	chem-assistent mcp-bridge    # the MCP server the CLI agents start (mcp_bridge.py)
//	chem-assistent self-test     # the installers' check of GTK, SourceView, keyring, pdfium, ipc ([--json])
//	chem-assistent setup-ai      # the installers' AI endpoint setup (setup_ai.py)
//	chem-assistent jupyter-container start|stop|status|remove   # optional local JupyterLab in Docker/Podman
//
// A second start of the app asks the running one to show the prompt (ipc "show") and exits. The running
// app has the ipc server, the top-bar icon (StatusNotifierItem), notifications for ended jobs and the
// global hotkey (app.Desktop).
//
// GTK runs on the main thread only. Under no desktop run it with `xvfb-run -a -s "-screen 0 1600x1000x24"`.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey/gnome"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// runSubcommand runs the subcommands that need no window (and no GTK): ok is false for a normal start.
func runSubcommand(args []string) (code int, ok bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case hotkey.Subcommand:
		if len(args) > 1 && args[1] == "--unregister" {
			return unregisterHotkey(), true
		}
		return hotkey.Notify(ipc.DefaultConfig()), true
	case "--unregister-hotkey":
		return unregisterHotkey(), true
	case "mcp-bridge":
		return runMCPBridge(args[1:]), true
	case "self-test": // selftest.go
		return runSelfTest(args[1:]), true
	case "setup-ai": // setupai.go
		return runSetupAI(), true
	case "jupyter-container": // jupytercontainer.go
		return runJupyterContainer(args[1:]), true
	case "version", "--version":
		fmt.Println("ChemAssistent", Version)
		return 0, true
	}
	return 0, false
}

// unregisterHotkey removes the GNOME shortcut (the uninstaller runs it).
func unregisterHotkey() int {
	problem, err := gnome.Unregister()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if problem != "" {
		fmt.Fprintln(os.Stderr, problem)
	}
	return 0
}

func main() {
	if code, ok := runSubcommand(os.Args[1:]); ok {
		os.Exit(code)
	}
	show := flag.Bool("show", false, "open the prompt at start")
	shot := flag.String("shot", "", "fake app: write PNGs of the prompt and the grown window into this directory and exit")
	flag.Parse()

	if *shot == "" && !*settingsFlag && app.SignalRunning(ipc.DefaultConfig()) {
		fmt.Println("ChemAssistent is already running; it opens the prompt.")
		return
	}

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

	stopRuntime, recoverPanic := startRuntime(runtime.GOOS) // Windows: app.log and the PID file
	defer recoverPanic()
	s := &shell{}
	deps := app.Deps{LoadOptions: config.Options{MainThread: true}}
	installCLIAgents(&deps)
	deps.Endpoint = func() (string, string) {
		if d := s.desktop.Load(); d != nil {
			return d.Endpoint()
		}
		return "", ""
	}
	a := app.NewApp(deps, func(e app.AppEvent) {
		if d := s.desktop.Load(); d != nil {
			d.HandleAppEvent(e) // JobItems -> the tray menu, JobNotice -> a notification
		}
	})
	source := eln.NewSource(eln.Options{})
	s.app, s.source = a, source
	d := s.newDesktop(a)
	s.desktop.Store(d)
	if err := d.StartIPC(); err != nil {
		// No second start, hotkey or CLI agent bridge then; the program ends with its window.
		logProblem("ipc", err)
		s.quitOnClose = true
	}
	a.StartJobs()
	trayShown := d.StartTray()
	if exe, err := os.Executable(); err == nil {
		d.RegisterHotkey(app.ConfiguredHotkey(), exe)
	}
	s.handleSignals()
	if *show || !trayShown { // without a top-bar icon the prompt is the only way in
		glib.IdleAdd(func() bool { s.showPrompt(); return false })
	}
	log.Printf("ChemAssistent running; config %s", paths.ConfigFile())
	gtk.Main()
	d.Close()
	a.Close(5 * time.Second)
	source.Close()                            // not deferred: os.Exit below skips deferred calls
	ui.LayoutSaver.Flush(ui.SaveFlushSeconds) // its goroutine dies with the process
	stopRuntime()
	os.Exit(0)
}

// shell owns the (at most one) window; its tabs are the conversations.
type shell struct {
	app *app.App
	win *ui.Window
	// desktop is the ipc server, top-bar icon, notifications and hotkey (set once at start).
	desktop atomic.Pointer[app.Desktop]
	// quitOnClose: the program ends with its window (no ipc server: nothing could show it again).
	quitOnClose bool
	// source is the ELN for the Explorer and the Details panel (nil = "not set up").
	source uilogic.Source
}

func (s *shell) options() ui.Options {
	return ui.Options{
		NotifyCard: func(conversation, purpose string) {
			if d := s.desktop.Load(); d != nil {
				d.NotifyCard(conversation, purpose)
			}
		},
		Source:       s.source,
		Install:      settingsform.ExplorerInstall(),
		OpenSettings: func() { openSettings(s.settingsParent(), nil) },
		OnClosed: func(w *ui.Window) {
			if s.win == w {
				s.win = nil
			}
			// Like app.py the program stays (top-bar icon, hotkey, second start) unless nothing could
			// show it again.
			if s.quitOnClose {
				glib.IdleAdd(func() bool {
					if s.win == nil {
						gtk.MainQuit()
					}
					return false
				})
			}
		},
	}
}

// window is the main window, made when there is none (the small prompt state until a conversation starts).
func (s *shell) window() *ui.Window {
	if s.win == nil || s.win.Closed() {
		w, err := ui.NewWindow(s.app, s.options())
		if err != nil {
			log.Fatal(err)
		}
		s.win = w
	}
	return s.win
}

// showPrompt is the tray's "Ask Chemotion…", the hotkey and a second start (T31): without the main
// window the small prompt, with it a new tab with the input focused.
func (s *shell) showPrompt() {
	w := s.window()
	defer s.followSettings()
	if w.Expanded() {
		w.NewTab()
		ui.PresentWindow(w.GtkWindow())
		return
	}
	w.OpenPrompt()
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
