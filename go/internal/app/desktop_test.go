package app

import (
	"context"
	"encoding/json"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notify"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tray"
)

// socketConfig is an ipc server in a throwaway directory (never the real runtime dir).
func socketConfig(t *testing.T) ipc.Config {
	t.Helper()
	dir, err := os.MkdirTemp("", "ca")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return ipc.Config{Socket: filepath.Join(dir, "s.sock")}
}

type calls struct {
	mu   sync.Mutex
	list []string
}

func (c *calls) add(s string) { c.mu.Lock(); c.list = append(c.list, s); c.mu.Unlock() }
func (c *calls) get() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.list...)
}
func (c *calls) waitFor(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range c.get() {
			if s == want {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%q did not happen; got %v", want, c.get())
}

func newDesktop(t *testing.T, e *env, rec *calls) *Desktop {
	t.Helper()
	if e.app == nil {
		e.app = NewApp(e.deps, nil)
		t.Cleanup(func() { e.app.Close(5 * time.Second) })
	}
	d := NewDesktop(DesktopOptions{App: e.app, IPC: socketConfig(t), IconDir: t.TempDir(),
		Main:             func(fn func()) { fn() },
		ShowPrompt:       func() { rec.add("show") },
		NewConversation:  func(empty bool) { rec.add("new") },
		OpenConversation: func(id string) { rec.add("open " + id) },
		OpenSettings:     func() { rec.add("settings") },
		Quit:             func() { rec.add("quit") },
		PanelSVG:         []byte("<svg/>"), AppSVG: []byte("<svg id='app'/>")})
	if err := d.StartIPC(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func TestSecondStartAndHotkeyOverIPC(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	rec := &calls{}
	d := newDesktop(t, e, rec)
	cfg := d.o.IPC
	if !SignalRunning(cfg) {
		t.Fatal("a running instance was not found")
	}
	rec.waitFor(t, "show")
	// one press does nothing, the second within the window opens the prompt
	before := len(rec.get())
	if err := cfg.Send(ipc.TypeHotkey); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if len(rec.get()) != before {
		t.Fatalf("a single press opened the prompt: %v", rec.get())
	}
	if err := cfg.Send(ipc.TypeHotkey); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(rec.get()) == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(rec.get()) != before+1 {
		t.Fatalf("calls = %v", rec.get())
	}
	d.Close()
	if SignalRunning(cfg) {
		t.Fatal("a closed server still answers")
	}
}

func TestBridgeExecuteOverIPCAndCardRejectedWhenTheClientDisconnects(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	rec := &calls{}
	d := newDesktop(t, e, rec)
	conv := e.start(StartOptions{Text: "hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	cfg := d.o.IPC
	call := func(ctx context.Context, session, code string) (string, error) {
		raw, err := cfg.Call(ctx, ipc.Request{Type: ipc.TypeExecute, Session: session, Purpose: "p", Code: code})
		if err != nil {
			return "", err
		}
		var answer struct{ Text string }
		if err := json.Unmarshal(raw, &answer); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return answer.Text, nil
	}
	if text, err := call(context.Background(), "wrong", "result = 1"); err != nil || text != ClosedText {
		t.Fatalf("%q %v", text, err)
	}
	// a card for the right session; Run answers over the connection
	done := make(chan string, 1)
	go func() { text, _ := call(context.Background(), "secret-token", "result = 1"); done <- text }()
	e.col.waitFor(isCardAdded, 0)
	card := conv.cardList()[0]
	card.Run(card.View().Code)
	if text := <-done; !strings.Contains(text, "The code ran") && !strings.Contains(text, "ran") {
		t.Fatalf("text = %q", text)
	}
	// the CLI is stopped while the card waits: the card is rejected, nobody is left waiting
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = call(ctx, "secret-token", "result = 2") }()
	e.col.waitFor(func(ev Event) bool { c, ok := ev.(CardAdded); return ok && c.Card.Number == 2 }, 0)
	cancel()
	deadline := time.Now().Add(3 * time.Second)
	for conv.cardList()[1].View().State != StateFailed {
		if time.Now().After(deadline) {
			t.Fatal("the card of the stopped CLI still waits")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestMCPToolsOverIPC(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	rec := &calls{}
	d := newDesktop(t, e, rec)
	conv := e.start(StartOptions{Text: "hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	raw, err := d.o.IPC.Call(context.Background(), ipc.Request{Type: ipc.TypeMCPTools, Session: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil || len(answer.Tools) != 1 || answer.Tools[0]["name"] != "mcp__fs__read" {
		t.Fatalf("%s %v", raw, err)
	}
	raw, _ = d.o.IPC.Call(context.Background(), ipc.Request{Type: ipc.TypeMCPList, Session: "secret-token"})
	if !strings.Contains(string(raw), `"fs: running"`) {
		t.Fatalf("%s", raw)
	}
}

func TestTrayMenuHasTheJobEntries(t *testing.T) {
	e, _, _ := newCLIEnv(t)
	d := NewDesktop(DesktopOptions{App: e.app0(t), IconDir: t.TempDir()})
	menu := d.trayMenu(nil)
	var labels []string
	for _, it := range menu {
		if it.Separator {
			labels = append(labels, "-")
		} else {
			labels = append(labels, it.Label)
		}
	}
	if got := strings.Join(labels, "|"); got != "Ask Chemotion…|New conversation|-|Settings…|Quit" {
		t.Fatal(got)
	}
	jobs := []MenuItem{{Separator: true}, {Label: "Job done: x – continue…", Conversation: "c1"}, {Label: "2 background jobs running"}}
	menu = d.trayMenu(jobs)
	labels = nil
	for _, it := range menu {
		if it.Separator {
			labels = append(labels, "-")
		} else {
			labels = append(labels, it.Label)
		}
	}
	if got := strings.Join(labels, "|"); got != "Ask Chemotion…|New conversation|-|Job done: x – continue…|2 background jobs running|-|Settings…|Quit" {
		t.Fatal(got)
	}
	if menu[3].Disabled || !menu[4].Disabled || menu[3].OnClick == nil {
		t.Fatalf("job items: %+v %+v", menu[3], menu[4])
	}
}

func (e *env) app0(t *testing.T) *App {
	if e.app == nil {
		e.app = NewApp(e.deps, nil)
		t.Cleanup(func() { e.app.Close(5 * time.Second) })
	}
	return e.app
}

var _ = jobs.Job{}

// --- the icon and the notifications, on a PRIVATE bus only ---------------------------------------

// privateBus connects to the private session bus of internal/tray/run-private.sh and skips anywhere else:
// a StatusNotifierItem or a notification on the user's real bus would show up on their desktop.
func privateBus(t *testing.T) func() (*dbus.Conn, error) {
	t.Helper()
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if os.Getenv("CHEMASSISTENT_PRIVATE_BUS") != "1" || !strings.Contains(addr, "/tmp/dbus-") {
		t.Skip("not on a private bus (run internal/tray/run-private.sh ./internal/app/...): refusing to touch the session bus")
	}
	if u, _ := user.Current(); u != nil && strings.Contains(addr, "/run/user/"+u.Uid+"/bus") {
		t.Fatalf("the address %q is the real session bus", addr)
	}
	return func() (*dbus.Conn, error) {
		conn, err := dbus.ConnectSessionBus()
		if err == nil {
			t.Cleanup(func() { conn.Close() })
		}
		return conn, err
	}
}

type fakeWatcher struct {
	mu    sync.Mutex
	items []string
}

func (w *fakeWatcher) RegisterStatusNotifierItem(sender dbus.Sender, service string) *dbus.Error {
	w.mu.Lock()
	w.items = append(w.items, service)
	w.mu.Unlock()
	return nil
}

type fakeNotifications struct {
	mu   sync.Mutex
	got  []map[string]any
	next uint32
}

func (s *fakeNotifications) Notify(app string, replaces uint32, icon, summary, body string, actions []string, hints map[string]dbus.Variant, timeout int32) (uint32, *dbus.Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.got = append(s.got, map[string]any{"app": app, "icon": icon, "summary": summary, "body": body, "actions": actions})
	return s.next, nil
}
func (s *fakeNotifications) CloseNotification(id uint32) *dbus.Error { return nil }
func (s *fakeNotifications) GetCapabilities() ([]string, *dbus.Error) {
	return []string{"actions"}, nil
}

func TestTrayAndNotificationsOnAPrivateBus(t *testing.T) {
	connect := privateBus(t)
	sconn, _ := connect()
	if err := sconn.Export(&fakeWatcher{}, "/StatusNotifierWatcher", "org.kde.StatusNotifierWatcher"); err != nil {
		t.Fatal(err)
	}
	if r, err := sconn.RequestName("org.kde.StatusNotifierWatcher", dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(r, err)
	}
	server := &fakeNotifications{}
	if err := sconn.Export(server, "/org/freedesktop/Notifications", "org.freedesktop.Notifications"); err != nil {
		t.Fatal(err)
	}
	if r, err := sconn.RequestName("org.freedesktop.Notifications", dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatal(r, err)
	}

	e := newEnv(t)
	rec := &calls{}
	iconDir := t.TempDir()
	active := false
	e.app = NewApp(e.deps, nil)
	t.Cleanup(func() { e.app.Close(5 * time.Second) })
	d := NewDesktop(DesktopOptions{App: e.app, Main: func(fn func()) { fn() }, Bus: connect, IconDir: iconDir,
		ShowPrompt:       func() { rec.add("show") },
		NewConversation:  func(empty bool) { rec.add("new") },
		OpenConversation: func(id string) { rec.add("open " + id) },
		OpenSettings:     func() { rec.add("settings") }, Quit: func() { rec.add("quit") },
		WindowActive: func() bool { return active },
		PanelSVG:     []byte("<svg id='panel'/>"), AppSVG: []byte("<svg id='app'/>")})
	t.Cleanup(d.Close)
	if !d.StartTray() {
		t.Fatal("the icon did not register with the watcher")
	}
	if data, err := os.ReadFile(filepath.Join(iconDir, "chem-assistent-panel.svg")); err != nil || string(data) != "<svg id='panel'/>" {
		t.Fatalf("icon file: %q %v", data, err)
	}
	client, _ := connect()
	service := ""
	var names []string
	if err := client.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.HasPrefix(n, "org.kde.StatusNotifierItem-") {
			service = n
		}
	}
	if service == "" {
		t.Fatalf("no item among %v", names)
	}
	click := func(id int32) {
		t.Helper()
		if call := client.Object(service, "/MenuBar").Call("com.canonical.dbusmenu.Event", 0, id, "clicked", dbus.MakeVariant(""), uint32(0)); call.Err != nil {
			t.Fatal(call.Err)
		}
	}
	// clickLabel clicks the entry with this label in the menu's current layout (ids change with every
	// new menu, as a tray host sees them).
	clickLabel := func(label string) {
		t.Helper()
		var rev uint32
		var root struct {
			ID       int32
			Props    map[string]dbus.Variant
			Children []dbus.Variant
		}
		if err := client.Object(service, "/MenuBar").Call("com.canonical.dbusmenu.GetLayout", 0, int32(0), int32(-1), []string{}).Store(&rev, &root); err != nil {
			t.Fatal(err)
		}
		for _, child := range root.Children {
			var item struct {
				ID       int32
				Props    map[string]dbus.Variant
				Children []dbus.Variant
			}
			if err := dbus.Store([]any{child.Value()}, &item); err != nil {
				t.Fatal(err)
			}
			if v, ok := item.Props["label"]; ok && v.Value() == label {
				click(item.ID)
				return
			}
		}
		t.Fatalf("no menu entry %q", label)
	}
	click(1)
	click(2)
	rec.waitFor(t, "show")
	rec.waitFor(t, "new")
	if call := client.Object(service, "/StatusNotifierItem").Call("org.kde.StatusNotifierItem.SecondaryActivate", 0, int32(0), int32(0)); call.Err != nil {
		t.Fatal(call.Err)
	}
	// a finished job: its entry appears in the menu, clicking it opens the conversation
	d.HandleAppEvent(JobItems{Items: []MenuItem{{Separator: true}, {Label: "Job done: opt – continue…", Conversation: "conv-9"}}})
	clickLabel("Job done: opt – continue…")
	rec.waitFor(t, "open conv-9")
	clickLabel(MenuSettings)
	rec.waitFor(t, "settings")
	clickLabel(MenuQuit)
	rec.waitFor(t, "quit")

	// notifications: not for the open conversation while its window has the focus
	active = true
	d.HandleAppEvent(JobNotice{JobID: "j1", Conversation: "conv-9", Purpose: "Optimise", Verb: "finished", InOpenConversation: true})
	time.Sleep(100 * time.Millisecond)
	server.mu.Lock()
	n := len(server.got)
	server.mu.Unlock()
	if n != 0 {
		t.Fatal("notified although the user is looking at the conversation")
	}
	active = false
	d.HandleAppEvent(JobNotice{JobID: "j1", Conversation: "conv-9", Purpose: "Optimise", Verb: "finished", InOpenConversation: true})
	server.mu.Lock()
	defer server.mu.Unlock()
	if len(server.got) != 1 {
		t.Fatalf("notifications: %v", server.got)
	}
	g := server.got[0]
	if g["app"] != "chem-assistent" || g["summary"] != "Background job finished" || g["body"] != "Optimise" ||
		!strings.HasSuffix(g["icon"].(string), "chem-assistent.svg") || len(g["actions"].([]string)) != 4 {
		t.Fatalf("notification = %v", g)
	}
}

func TestWindowsStatusIconTray(t *testing.T) {
	goos = "windows" // the Windows branch of StartTray, with a fake icon instead of GTK
	t.Cleanup(func() { goos = runtime.GOOS })
	e, _, _ := newCLIEnv(t)
	rec := &calls{}
	var menu []tray.Item
	var activate func()
	closed := false
	d := NewDesktop(DesktopOptions{App: e.app0(t), IconDir: t.TempDir(),
		Main:       func(fn func()) { fn() },
		ShowPrompt: func() { rec.add("show") }, OpenSettings: func() { rec.add("settings") },
		Quit: func() { rec.add("quit") }, NewConversation: func(bool) { rec.add("new") },
		StatusIcon: func(m []tray.Item, onActivate func()) (func([]tray.Item), func(), error) {
			menu, activate = m, onActivate
			return func(m []tray.Item) { menu = m }, func() { closed = true }, nil
		},
		Bus: func() (*dbus.Conn, error) { t.Fatal("the Windows tray must not use the session bus"); return nil, nil }})
	if !d.StartTray() {
		t.Fatal("no tray")
	}
	if d.Tray() != nil {
		t.Fatal("no StatusNotifierItem on Windows")
	}
	activate() // a left click asks
	menu[0].OnClick()
	menu[len(menu)-2].OnClick()
	menu[len(menu)-1].OnClick()
	for _, want := range []string{"show", "settings", "quit"} {
		rec.waitFor(t, want)
	}
	d.HandleAppEvent(JobItems{Items: []MenuItem{{Separator: true}, {Label: "2 background jobs running"}}})
	if len(menu) != 7 || menu[3].Label != "2 background jobs running" {
		t.Fatalf("menu not updated: %+v", menu)
	}
	d.Close()
	if !closed {
		t.Fatal("icon not removed")
	}
	// Without a function (a build without GTK) the prompt opens instead.
	d = NewDesktop(DesktopOptions{App: e.app0(t), IconDir: t.TempDir()})
	if d.StartTray() {
		t.Fatal("tray without StatusIcon")
	}
}

// T33: a card that waits in a tab the user does not see raises a notification whose action selects the
// conversation (fake notifier: no bus).
func TestNotifyCardShowsAnActionThatOpensTheConversation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no notifications on Windows")
	}
	e := newEnv(t)
	rec := &calls{}
	var got []notify.Notification
	d := NewDesktop(DesktopOptions{App: e.app0(t), Main: func(fn func()) { fn() },
		OpenConversation: func(id string) { rec.add("open " + id) },
		ShowNotification: func(n notify.Notification) { got = append(got, n) }})
	d.NotifyCard("conv-7", "List the samples")
	if len(got) != 1 || got[0].Summary != "Code waits for your confirmation" || got[0].Body != "List the samples" || len(got[0].Actions) != 2 {
		t.Fatalf("notification = %+v", got)
	}
	got[0].Actions[0].OnInvoked()
	rec.waitFor(t, "open conv-7")
}
