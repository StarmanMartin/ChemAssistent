package app

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey"
	"github.com/StarmanMartin/ChemAssistent/go/internal/hotkey/gnome"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notify"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tray"
)

// The desktop integration of ChemAssistentApp (app.py): the ipc server (second start, hotkey, the CLI
// agents' bridge), the top-bar icon with its menu, notifications for ended jobs and the global hotkey.
// It is GTK-free: everything that touches windows goes through DesktopOptions' functions, which the binary
// runs on the GTK main thread.

// IconID is APP_ID: the tray item's id and the notifications' application name.
const IconID = "chem-assistent"

// PanelIconName is the tray icon (chem-assistent-panel.svg in the icon theme path).
const PanelIconName = "chem-assistent-panel"

// TrayWait is how long the tray item may take to register with the watcher before the prompt opens at
// start (no top-bar icon: otherwise the app would be invisible).
var TrayWait = 1500 * time.Millisecond

// Tray menu labels (app._build_menu).
const (
	MenuAsk      = "Ask Chemotion…"
	MenuNew      = "New conversation"
	MenuSettings = "Settings…"
	MenuQuit     = "Quit"
)

// DesktopOptions connect the desktop integration with the windows. Every function may be nil; the
// ones that act on windows are called on the UI thread (Main).
type DesktopOptions struct {
	App *App
	// IPC says where the ipc server listens (default ipc.DefaultConfig()).
	IPC ipc.Config
	// Main runs fn on the UI thread (the binary: glib.IdleAdd). Default: in a new goroutine.
	Main func(fn func())
	// ShowPrompt is the top-bar "Ask Chemotion…", the hotkey and a second start (T31): the small prompt
	// when no main window is open, else a new tab with the input focused.
	ShowPrompt func()
	// NewConversation is "New conversation": a new empty tab (or the empty conversation view when no main
	// window is open). Open conversations stay open.
	NewConversation func(empty bool)
	// OpenConversation shows a conversation (a job of it ended): its tab when it is open, else a new tab.
	OpenConversation func(id string)
	OpenSettings     func()
	Quit             func()
	// WindowActive says whether the main window has the focus (a notification for the conversation of the
	// selected tab is then not needed).
	WindowActive func() bool
	// StatusIcon shows the Windows notification-area icon (Gtk.StatusIcon, package ui; GTK is not
	// imported here): it is called once on the UI thread with the menu and the left click (Ask) and
	// returns the functions that replace the menu (any goroutine) and remove the icon. nil: no icon.
	StatusIcon func(menu []tray.Item, onActivate func()) (setMenu func([]tray.Item), closeIcon func(), err error)
	// Bus connects to the session bus (default dbus.ConnectSessionBus).
	Bus func() (*dbus.Conn, error)
	// IconDir receives the icon files (the tray's icon theme path, the notifications' icon);
	// PanelSVG/AppSVG are chem-assistent-panel.svg and chem-assistent.svg.
	IconDir          string
	PanelSVG, AppSVG []byte
	Logger           *slog.Logger
	// ShowNotification replaces the desktop notification (tests: a fake notifier); nil = the session bus.
	ShowNotification func(notify.Notification)
}

// Desktop is the integration; create it with NewDesktop.
type Desktop struct {
	o      DesktopOptions
	log    *slog.Logger
	double hotkey.Double

	mu          sync.Mutex
	server      *ipc.Server
	tray        *tray.Tray
	statusSet   func([]tray.Item)
	statusClose func()
	notifier    *notify.Notifier
	appIcon     string
	items       []MenuItem
	stopKey     func()
	closed      bool
}

// NewDesktop makes the integration (nothing runs before Start*).
func NewDesktop(o DesktopOptions) *Desktop {
	d := &Desktop{o: o, log: o.Logger}
	if d.log == nil {
		d.log = slog.Default()
	}
	if o.Bus == nil {
		d.o.Bus = func() (*dbus.Conn, error) { return dbus.ConnectSessionBus() }
	}
	if o.Main == nil {
		d.o.Main = func(fn func()) { go fn() }
	}
	if (o.IPC == ipc.Config{}) {
		d.o.IPC = ipc.DefaultConfig()
	}
	d.items = o.App.JobMenuItems()
	return d
}

func (d *Desktop) main(fn func(), enabled bool) {
	if fn != nil && enabled {
		d.o.Main(fn)
	}
}

// --- ipc ---------------------------------------------------------------------------------------

// SignalRunning is RequestServer.signal_running_instance: true if another instance runs; it was asked
// to show the prompt.
func SignalRunning(cfg ipc.Config) bool {
	if (cfg == ipc.Config{}) {
		cfg = ipc.DefaultConfig()
	}
	return cfg.Send(ipc.TypeShow) == nil
}

// StartIPC starts the server (RequestServer.start). It fails when the socket cannot be made; the
// program then runs without a second-start/hotkey/bridge channel.
func (d *Desktop) StartIPC() error {
	srv := ipc.NewServer(d.o.IPC, d)
	if err := srv.Listen(); err != nil {
		return err
	}
	d.mu.Lock()
	d.server = srv
	d.mu.Unlock()
	return nil
}

// Endpoint is the server's address and token (the CLI agents' bridge connects there); empty without
// a server.
func (d *Desktop) Endpoint() (address, token string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.server == nil {
		return "", ""
	}
	return d.server.Address(), d.server.Token()
}

// Show is the second start of the app: open the prompt.
func (d *Desktop) Show() { d.main(d.o.ShowPrompt, true) }

// Hotkey is a press of the global hotkey: two within hotkey.DoubleWindow open the prompt.
func (d *Desktop) Hotkey() {
	if d.double.Press() {
		d.main(d.o.ShowPrompt, true)
	}
}

// Execute is a CLI agent's execute_python or MCP call (execute_for_bridge).
func (d *Desktop) Execute(ctx context.Context, session, purpose, code, target, tool string) string {
	return d.o.App.ExecuteForBridge(ctx, session, purpose, code, target, tool)
}

// MCP answers the bridge's "mcp_tools" and "mcp_list".
func (d *Desktop) MCP(ctx context.Context, session, kind string) any {
	return d.o.App.MCPForBridge(ctx, session, kind)
}

var _ ipc.Handler = (*Desktop)(nil)

// --- the top-bar icon -------------------------------------------------------------------------------

// trayMenu is _build_menu + _update_job_items.
func (d *Desktop) trayMenu(jobs []MenuItem) []tray.Item {
	items := []tray.Item{
		{Label: MenuAsk, OnClick: func() { d.main(d.o.ShowPrompt, true) }},
		{Label: MenuNew, OnClick: func() { d.main(func() { d.o.NewConversation(true) }, d.o.NewConversation != nil) }},
	}
	for _, job := range jobs {
		job := job
		item := tray.Item{Label: job.Label, Separator: job.Separator, Disabled: !job.Separator && job.Conversation == ""}
		if job.Conversation != "" {
			item.OnClick = func() { d.OpenConversation(job.Conversation) }
		}
		items = append(items, item)
	}
	return append(items,
		tray.Item{Separator: true},
		tray.Item{Label: MenuSettings, OnClick: func() { d.main(d.o.OpenSettings, true) }},
		tray.Item{Label: MenuQuit, OnClick: func() { d.main(d.o.Quit, true) }})
}

// OpenConversation continues a conversation on the UI thread.
func (d *Desktop) OpenConversation(id string) {
	d.main(func() { d.o.OpenConversation(id) }, d.o.OpenConversation != nil)
}

// goos is runtime.GOOS (tests switch the platform).
var goos = runtime.GOOS

// startStatusIcon is the Windows tray (app._build_status_icon): the same menu as the top-bar item, a
// left click opens the prompt. Call it on the UI thread.
func (d *Desktop) startStatusIcon() bool {
	if d.o.StatusIcon == nil {
		return false
	}
	d.mu.Lock()
	jobs := d.items
	d.mu.Unlock()
	set, closeIcon, err := d.o.StatusIcon(d.trayMenu(jobs), func() { d.main(d.o.ShowPrompt, true) })
	if err != nil {
		d.log.Warn("Could not make the tray icon", "error", err)
		return false
	}
	d.mu.Lock()
	d.statusSet, d.statusClose = set, closeIcon
	d.mu.Unlock()
	return true
}

// StartTray shows the icon (_build_indicator): the item with the menu "Ask Chemotion…" (also the
// middle click), "New conversation", the job entries, "Settings…" and "Quit". It reports whether the
// top bar took the icon within TrayWait; false (no bus, no StatusNotifierWatcher, e.g. no AppIndicator
// extension) means the app should open the prompt, as Python does without the AppIndicator library.
// The item registers later if the watcher appears.
func (d *Desktop) StartTray() bool {
	if goos == "windows" {
		return d.startStatusIcon() // a Gtk.StatusIcon (package ui), not a StatusNotifierItem
	}
	themePath, err := tray.WriteIcon(d.o.IconDir, PanelIconName, d.o.PanelSVG)
	if err != nil {
		d.log.Warn("Could not write the tray icon", "error", err)
		return false
	}
	conn, err := d.o.Bus()
	if err != nil {
		d.log.Warn("No session bus; no top-bar icon", "error", err)
		return false
	}
	d.mu.Lock()
	jobs := d.items
	d.mu.Unlock()
	t, err := tray.New(conn, tray.Options{ID: IconID, Title: "ChemAssistent", Tooltip: "ChemAssistent: ask Chemotion",
		IconName: PanelIconName, IconThemePath: themePath,
		OnActivate:  func() { d.main(d.o.ShowPrompt, true) },
		OnSecondary: func() { d.main(d.o.ShowPrompt, true) },
		Menu:        d.trayMenu(jobs)})
	if err != nil {
		d.log.Warn("Could not make the top-bar icon", "error", err)
		return false
	}
	d.mu.Lock()
	d.tray = t
	d.mu.Unlock()
	if !t.WaitRegistered(TrayWait) {
		d.log.Warn("No StatusNotifierWatcher (the GNOME AppIndicator extension?); no top-bar icon yet")
		return false
	}
	return true
}

// Tray is the tray item (nil before StartTray succeeded); tests.
func (d *Desktop) Tray() *tray.Tray {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tray
}

// HandleAppEvent takes the App's events (the AppSink): job entries of the menu, notifications.
func (d *Desktop) HandleAppEvent(e AppEvent) {
	switch e := e.(type) {
	case JobItems:
		d.mu.Lock()
		d.items = e.Items
		t, set := d.tray, d.statusSet
		d.mu.Unlock()
		if t != nil {
			t.SetMenu(d.trayMenu(e.Items))
		}
		if set != nil {
			set(d.trayMenu(e.Items))
		}
	case JobNotice:
		d.main(func() { d.notifyJob(e) }, true)
	}
}

// notifyJob is _notify_job (UI thread: the window's focus is asked).
func (d *Desktop) notifyJob(n JobNotice) {
	if runtime.GOOS == "windows" {
		return // no notifications there (the menu entry is)
	}
	if n.InOpenConversation && d.o.WindowActive != nil && d.o.WindowActive() {
		return // the user sees it
	}
	open := func() { d.OpenConversation(n.Conversation) }
	d.show(notify.Notification{AppName: IconID, Summary: "Background job " + n.Verb, Body: n.Purpose,
		Actions: []notify.Action{{Key: "default", Label: "Continue", OnInvoked: open},
			{Key: "continue", Label: "Continue the conversation", OnInvoked: open}}})
}

// NotifyCard tells the user that a code card waits for their confirmation in a conversation they are
// not looking at (a background tab, or the window without the focus; the window decides). The action
// selects the conversation's tab. Not on Windows (like the job notifications). Call it on the UI thread.
func (d *Desktop) NotifyCard(conversation, purpose string) {
	if runtime.GOOS == "windows" && d.o.ShowNotification == nil {
		return
	}
	open := func() { d.OpenConversation(conversation) }
	d.show(notify.Notification{AppName: IconID, Summary: "Code waits for your confirmation", Body: purpose,
		Actions: []notify.Action{{Key: "default", Label: "Show", OnInvoked: open},
			{Key: "show", Label: "Show the conversation", OnInvoked: open}}})
}

// show sends the notification (with the app's icon) through the session bus, or DesktopOptions.ShowNotification.
func (d *Desktop) show(n notify.Notification) {
	if d.o.ShowNotification != nil {
		d.o.ShowNotification(n)
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	if d.notifier == nil {
		conn, err := d.o.Bus()
		if err == nil {
			d.notifier, err = notify.New(conn)
		}
		if err != nil {
			d.mu.Unlock()
			d.log.Warn("Could not show a notification", "error", err) // the menu entry is there anyway
			return
		}
	}
	notifier := d.notifier
	icon := d.appIcon
	d.mu.Unlock()
	if icon == "" && d.o.IconDir != "" && len(d.o.AppSVG) > 0 {
		if dir, err := tray.WriteIcon(d.o.IconDir, "chem-assistent", d.o.AppSVG); err == nil {
			icon = filepath.Join(dir, "chem-assistent.svg")
			d.mu.Lock()
			d.appIcon = icon
			d.mu.Unlock()
		}
	}
	n.Icon = icon
	if _, err := notifier.Show(n); err != nil {
		d.log.Warn("Could not show a notification", "error", err)
	}
}

// --- the global hotkey ------------------------------------------------------------------------------

// RegisterHotkey is _register_hotkey. accelerator is the settings' hotkey ("" = off); binary is this
// program (GNOME runs "<binary> hotkey" on every press). GNOME: the custom keybinding is (re)written, so
// the last started copy owns it. Windows: RegisterHotKey, at start only. It returns the problem text
// ("" = fine).
func (d *Desktop) RegisterHotkey(accelerator, binary string) string {
	accelerator = strings.TrimSpace(accelerator)
	if runtime.GOOS != "windows" {
		problem, err := gnome.Register(accelerator, hotkey.Command(binary))
		if err != nil { // dconf/D-Bus trouble must not stop the app
			problem = fmt.Sprintf("Could not set the GNOME shortcut: %v", err)
		}
		if problem != "" {
			d.log.Warn(problem)
		}
		return problem
	}
	if accelerator == "" {
		return ""
	}
	mods, name, ok := hotkey.ParseAccelerator(accelerator)
	key, okKey := hotkey.VirtualKey(name)
	if !ok || !okKey {
		problem := fmt.Sprintf("Hotkey %q is not supported on Windows (use space, a-z, 0-9 or F1-F12)", accelerator)
		d.log.Warn(problem)
		return problem
	}
	stop, err := hotkey.Listen(mods, key, d.Hotkey)
	if err != nil {
		problem := fmt.Sprintf("Could not register the hotkey %s: %v", accelerator, err)
		d.log.Warn(problem)
		return problem
	}
	d.mu.Lock()
	d.stopKey = stop
	d.mu.Unlock()
	return ""
}

// ConfiguredHotkey reads the settings' hotkey without the keyring.
func ConfiguredHotkey() string {
	raw := config.ReadRawConfig(config.Options{NoSecrets: true})
	return strings.TrimSpace(raw.Map.Str("hotkey"))
}

// Close ends the server, the icon and the notifications.
func (d *Desktop) Close() {
	d.mu.Lock()
	d.closed = true
	srv, t, n, stop, status := d.server, d.tray, d.notifier, d.stopKey, d.statusClose
	d.server, d.tray, d.notifier, d.stopKey, d.statusSet, d.statusClose = nil, nil, nil, nil, nil, nil
	d.mu.Unlock()
	if srv != nil {
		srv.Close()
	}
	if t != nil {
		t.Close()
	}
	if n != nil {
		n.Stop()
	}
	if stop != nil {
		stop()
	}
	if status != nil {
		status()
	}
}
