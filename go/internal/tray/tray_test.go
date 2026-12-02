package tray

import (
	"os"
	"os/user"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// privateBus returns a connection to the PRIVATE session bus of run-private.sh
// and skips the test anywhere else: an SNI item on the user's real bus would
// show a second icon in their top bar.
func privateBus(t *testing.T) func() *dbus.Conn {
	t.Helper()
	addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if os.Getenv("CHEMASSISTENT_PRIVATE_BUS") != "1" || !strings.Contains(addr, "/tmp/dbus-") {
		t.Skip("not on a private bus (run internal/tray/run-private.sh): refusing to touch the session bus")
	}
	if u, _ := user.Current(); u != nil && strings.Contains(addr, "/run/user/"+u.Uid+"/bus") {
		t.Fatalf("the address %q is the real session bus", addr)
	}
	return func() *dbus.Conn {
		conn, err := dbus.ConnectSessionBus()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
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

func (w *fakeWatcher) registered() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.items...)
}

func startWatcher(t *testing.T, conn *dbus.Conn) *fakeWatcher {
	w := &fakeWatcher{}
	if err := conn.Export(w, watcherPath, watcherIface); err != nil {
		t.Fatal(err)
	}
	reply, err := conn.RequestName(watcherName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("watcher name: %v %v", reply, err)
	}
	return w
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 300; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", what)
}

type rootLayout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

func getLayout(t *testing.T, client *dbus.Conn, service string) (uint32, []layout, map[string]dbus.Variant) {
	t.Helper()
	var rev uint32
	var out rootLayout
	call := client.Object(service, menuPath).Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{})
	if call.Err != nil {
		t.Fatal(call.Err)
	}
	if err := call.Store(&rev, &out); err != nil {
		t.Fatal(err)
	}
	var children []layout
	for _, c := range out.Children {
		var l layout
		if err := dbus.Store([]any{c.Value()}, &l); err != nil {
			t.Fatal(err)
		}
		children = append(children, l)
	}
	return rev, children, out.Props
}

func chans(n int) []chan struct{} {
	out := make([]chan struct{}, n)
	for i := range out {
		out[i] = make(chan struct{}, 4)
	}
	return out
}

func got(t *testing.T, ch chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("%s did not run", what)
	}
}

func TestTrayOnPrivateBus(t *testing.T) {
	connect := privateBus(t)
	watcher := startWatcher(t, connect())
	client := connect()

	c := chans(5)
	tr, err := New(connect(), Options{
		ID: "chem-assistent", Title: "ChemAssistent", Tooltip: "ChemAssistent: ask Chemotion",
		IconName: "chem-assistent-panel", IconThemePath: "/some/dir",
		OnActivate: func() { c[3] <- struct{}{} }, OnSecondary: func() { c[4] <- struct{}{} },
		Menu: []Item{
			{Label: "Ask Chemotion…", OnClick: func() { c[0] <- struct{}{} }},
			{Label: "New conversation", OnClick: func() { c[1] <- struct{}{} }},
			{Separator: true},
			{Label: "Quit", OnClick: func() { c[2] <- struct{}{} }},
			{Label: "3 background jobs running", Disabled: true, OnClick: func() { t.Error("disabled item ran") }},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if !tr.WaitRegistered(3 * time.Second) {
		t.Fatal("not registered")
	}
	if items := watcher.registered(); len(items) != 1 || items[0] != tr.name || !strings.HasPrefix(items[0], "org.kde.StatusNotifierItem-") {
		t.Fatalf("watcher got %v", items)
	}

	obj := client.Object(tr.name, itemPath)
	for prop, want := range map[string]any{"Id": "chem-assistent", "Title": "ChemAssistent", "IconName": "chem-assistent-panel",
		"IconThemePath": "/some/dir", "Category": "ApplicationStatus", "Status": "Active", "ItemIsMenu": true, "Menu": menuPath} {
		v, err := obj.GetProperty(itemIface + "." + prop)
		if err != nil || v.Value() != want {
			t.Errorf("%s = %v (%v), want %v", prop, v.Value(), err, want)
		}
	}
	if v, err := obj.GetProperty(itemIface + ".ToolTip"); err != nil || v.Signature().String() != "(sa(iiay)ss)" {
		t.Errorf("ToolTip %v %v", v, err)
	}
	if v, err := obj.GetProperty(itemIface + ".IconPixmap"); err != nil || v.Signature().String() != "a(iiay)" {
		t.Errorf("IconPixmap %v %v", v, err)
	}

	rev, children, rootProps := getLayout(t, client, tr.name)
	if rev != 1 || rootProps["children-display"].Value() != "submenu" || len(children) != 5 {
		t.Fatalf("layout rev %d root %v children %d", rev, rootProps, len(children))
	}
	if children[0].Props["label"].Value() != "Ask Chemotion…" || children[0].Props["enabled"].Value() != true {
		t.Errorf("item 1: %v", children[0].Props)
	}
	if children[2].Props["type"].Value() != "separator" {
		t.Errorf("item 3: %v", children[2].Props)
	}
	if children[4].Props["enabled"].Value() != false {
		t.Errorf("item 5 enabled: %v", children[4].Props)
	}

	menu := client.Object(tr.name, menuPath)
	for id, ch := range map[int32]chan struct{}{1: c[0], 2: c[1], 4: c[2]} {
		if call := menu.Call(menuIface+".Event", 0, id, "clicked", dbus.MakeVariant(""), uint32(0)); call.Err != nil {
			t.Fatal(call.Err)
		}
		got(t, ch, "menu click")
	}
	menu.Call(menuIface+".Event", 0, int32(5), "clicked", dbus.MakeVariant(""), uint32(0)) // disabled: no callback
	menu.Call(menuIface+".Event", 0, int32(1), "hovered", dbus.MakeVariant(""), uint32(0))
	if call := menu.Call(menuIface+".Event", 0, int32(99), "clicked", dbus.MakeVariant(""), uint32(0)); call.Err == nil {
		t.Error("unknown item accepted")
	}
	var groups []struct {
		ID    int32
		Props map[string]dbus.Variant
	}
	if err := menu.Call(menuIface+".GetGroupProperties", 0, []int32{2, 0}, []string{"label"}).Store(&groups); err != nil || len(groups) != 2 ||
		groups[0].Props["label"].Value() != "New conversation" || len(groups[0].Props) != 1 {
		t.Errorf("group props %v %v", groups, err)
	}
	var needUpdate bool
	if err := menu.Call(menuIface+".AboutToShow", 0, int32(0)).Store(&needUpdate); err != nil || needUpdate {
		t.Errorf("AboutToShow %v %v", needUpdate, err)
	}

	if call := obj.Call(itemIface+".Activate", 0, int32(1), int32(2)); call.Err != nil {
		t.Fatal(call.Err)
	}
	got(t, c[3], "Activate")
	if call := obj.Call(itemIface+".SecondaryActivate", 0, int32(1), int32(2)); call.Err != nil {
		t.Fatal(call.Err)
	}
	got(t, c[4], "SecondaryActivate")

	// the job items change: LayoutUpdated with a new revision
	updates := make(chan *dbus.Signal, 4)
	client.Signal(updates)
	if err := client.AddMatchSignal(dbus.WithMatchObjectPath(menuPath), dbus.WithMatchInterface(menuIface), dbus.WithMatchMember("LayoutUpdated")); err != nil {
		t.Fatal(err)
	}
	tr.SetMenu([]Item{{Label: "Ask Chemotion…"}, {Label: "Job done: x – continue…", OnClick: func() { c[0] <- struct{}{} }}})
	select {
	case sig := <-updates:
		if sig.Body[0].(uint32) != 2 {
			t.Errorf("revision %v", sig.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no LayoutUpdated")
	}
	rev, children, _ = getLayout(t, client, tr.name)
	if rev != 2 || len(children) != 2 || children[1].Props["label"].Value() != "Job done: x – continue…" {
		t.Errorf("new layout %d %v", rev, children)
	}
	// The new entries have new ids: a click from the old layout (id 2 was "New conversation") finds
	// nothing instead of the entry now at that position.
	if call := menu.Call(menuIface+".Event", 0, int32(2), "clicked", dbus.MakeVariant(""), uint32(0)); call.Err == nil {
		t.Error("a stale id from the old layout was accepted")
	}
	if children[1].ID <= 5 {
		t.Errorf("the new entry reuses an old id: %d", children[1].ID)
	}
	menu.Call(menuIface+".Event", 0, children[1].ID, "clicked", dbus.MakeVariant(""), uint32(0))
	got(t, c[0], "new item click")

	tr.SetTooltip("2 jobs")
	tr.SetStatus("Passive")
	waitFor(t, "status", func() bool {
		v, err := obj.GetProperty(itemIface + ".Status")
		return err == nil && v.Value() == "Passive"
	})

	// the introspection lists the interfaces
	var xml string
	if err := obj.Call("org.freedesktop.DBus.Introspectable.Introspect", 0).Store(&xml); err != nil ||
		!strings.Contains(xml, "SecondaryActivate") || !strings.Contains(xml, "NewStatus") {
		t.Errorf("introspection %v %q", err, xml)
	}

	tr.Close()
	waitFor(t, "name released", func() bool {
		var owned bool
		client.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, tr.name).Store(&owned)
		return !owned
	})
}

func TestTrayRegistersWhenWatcherAppearsLater(t *testing.T) {
	connect := privateBus(t)
	tr, err := New(connect(), Options{ID: "x", Title: "X", IconName: "x", Menu: []Item{{Label: "a"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if tr.Registered() || tr.WaitRegistered(100*time.Millisecond) {
		t.Fatal("registered without a watcher")
	}
	wconn := connect()
	watcher := startWatcher(t, wconn)
	if !tr.WaitRegistered(3 * time.Second) {
		t.Fatal("did not register when the watcher appeared")
	}
	if items := watcher.registered(); len(items) != 1 {
		t.Fatalf("watcher got %v", items)
	}
	// the watcher restarts (GNOME extension toggled): it forgot the item
	wconn.Close()
	w2 := startWatcher(t, connect())
	waitFor(t, "re-register", func() bool { return len(w2.registered()) == 1 })
}

func TestWriteIcon(t *testing.T) {
	dir := t.TempDir() + "/icons"
	got, err := WriteIcon(dir, "ic", []byte("<svg/>"))
	if err != nil || got != dir {
		t.Fatal(got, err)
	}
	if data, _ := os.ReadFile(dir + "/ic.svg"); string(data) != "<svg/>" {
		t.Errorf("%q", data)
	}
	if _, err := WriteIcon(dir, "ic", []byte("<svg2/>")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(dir + "/ic.svg"); string(data) != "<svg2/>" {
		t.Errorf("%q", data)
	}
}
