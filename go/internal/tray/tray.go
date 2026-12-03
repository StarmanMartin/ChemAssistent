// Package tray is the top-bar icon on Linux: a StatusNotifierItem
// (org.kde.StatusNotifierItem) with its menu (com.canonical.dbusmenu) on
// godbus, registered with org.kde.StatusNotifierWatcher (the GNOME
// AppIndicator extension, KDE). It replaces the Ayatana AppIndicator of the
// Python app, has no GTK and no cgo. GNOME's extension never sends a plain
// left click: a left click opens the menu, a middle click is
// SecondaryActivate, so the app wires "Ask Chemotion…" to both OnSecondary
// and the first menu entry (as Python did).
//
// Windows has no SNI; there the icon is a Gtk.StatusIcon built in package ui.
package tray

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	itemPath     = dbus.ObjectPath("/StatusNotifierItem")
	menuPath     = dbus.ObjectPath("/MenuBar")
	itemIface    = "org.kde.StatusNotifierItem"
	menuIface    = "com.canonical.dbusmenu"
	watcherName  = "org.kde.StatusNotifierWatcher"
	watcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	watcherIface = "org.kde.StatusNotifierWatcher"
)

// Pixmap is one ARGB32 (network byte order: A, R, G, B per pixel) icon size.
type Pixmap struct {
	Width, Height int32
	Data          []byte
}

// Item is one menu entry. A separator has no label and no callback.
type Item struct {
	Label     string
	Separator bool
	Disabled  bool
	OnClick   func()
}

// Options describes the icon. IconName with IconThemePath finds
// <IconThemePath>/<IconName>.svg (see WriteIcon); IconPixmaps is the
// alternative without files.
type Options struct {
	ID            string // application id (also the SNI "Id")
	Title         string
	Tooltip       string
	IconName      string
	IconThemePath string
	IconPixmaps   []Pixmap
	// OnActivate (left click, if the host sends one) and OnSecondary (middle click)
	// run in their own goroutine; so do the menu callbacks.
	OnActivate  func()
	OnSecondary func()
	Menu        []Item
}

// WriteIcon writes svg as <dir>/<name>.svg (the icon theme path of a flat
// folder) and returns dir; the file is replaced only when its content differs.
func WriteIcon(dir, name string, svg []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name+".svg")
	if old, err := os.ReadFile(path); err == nil && string(old) == string(svg) {
		return dir, nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, svg, 0o644); err != nil {
		return "", err
	}
	return dir, paths.Replace(tmp, path)
}

type layout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type groupProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

// Tray is a registered (or waiting) status notifier item.
type Tray struct {
	conn *dbus.Conn
	name string
	opts Options
	prop *prop.Properties

	mu         sync.Mutex
	items      []Item
	idBase     int32 // the id before the first entry; SetMenu moves it past the old entries
	revision   uint32
	registered bool
	closed     bool
	regCh      chan struct{} // closed on the first registration
	stop       chan struct{}
}

// New exports the item and its menu on conn, claims org.kde.StatusNotifierItem-<pid>-1
// and registers with the watcher; when none runs (yet) it keeps watching and
// registers as soon as one appears (the GNOME extension may start later or
// restart). Check Registered/WaitRegistered to know whether the icon is shown.
func New(conn *dbus.Conn, opts Options) (*Tray, error) {
	t := &Tray{conn: conn, opts: opts, items: opts.Menu, revision: 1,
		name: fmt.Sprintf("%s-%d-1", itemIface, os.Getpid()), regCh: make(chan struct{}), stop: make(chan struct{})}

	if err := conn.Export(&sniMethods{t}, itemPath, itemIface); err != nil {
		return nil, err
	}
	tooltip := struct {
		IconName string
		Pixmaps  []Pixmap
		Title    string
		Text     string
	}{"", []Pixmap{}, opts.Title, opts.Tooltip}
	pixmaps := opts.IconPixmaps
	if pixmaps == nil {
		pixmaps = []Pixmap{}
	}
	itemProps, err := prop.Export(conn, itemPath, prop.Map{itemIface: {
		"Category":            {Value: "ApplicationStatus"},
		"Id":                  {Value: opts.ID},
		"Title":               {Value: opts.Title},
		"Status":              {Value: "Active", Writable: false, Emit: prop.EmitTrue},
		"WindowId":            {Value: int32(0)},
		"IconName":            {Value: opts.IconName},
		"IconThemePath":       {Value: opts.IconThemePath},
		"IconPixmap":          {Value: pixmaps},
		"OverlayIconName":     {Value: ""},
		"OverlayIconPixmap":   {Value: []Pixmap{}},
		"AttentionIconName":   {Value: ""},
		"AttentionIconPixmap": {Value: []Pixmap{}},
		"AttentionMovieName":  {Value: ""},
		"ToolTip":             {Value: tooltip},
		"ItemIsMenu":          {Value: true},
		"Menu":                {Value: menuPath},
	}})
	if err != nil {
		return nil, err
	}
	t.prop = itemProps
	if err := export(conn, itemPath, itemIface, &sniMethods{t}, itemProps, sig("NewTitle"), sig("NewIcon"), sig("NewToolTip"), sig("NewStatus", "s")); err != nil {
		return nil, err
	}

	if err := conn.Export(&menuMethods{t}, menuPath, menuIface); err != nil {
		return nil, err
	}
	menuProps, err := prop.Export(conn, menuPath, prop.Map{menuIface: {
		"Version":       {Value: uint32(3)},
		"TextDirection": {Value: "ltr"},
		"Status":        {Value: "normal"},
		"IconThemePath": {Value: []string{}},
	}})
	if err != nil {
		return nil, err
	}
	if err := export(conn, menuPath, menuIface, &menuMethods{t}, menuProps, sig("LayoutUpdated", "u", "i"), sig("ItemsPropertiesUpdated", "a(ia{sv})", "a(ias)")); err != nil {
		return nil, err
	}

	reply, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return nil, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return nil, fmt.Errorf("could not own %s", t.name)
	}

	signals := make(chan *dbus.Signal, 16)
	conn.Signal(signals)
	if err := conn.AddMatchSignal(dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchObjectPath("/org/freedesktop/DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, watcherName)); err != nil {
		conn.RemoveSignal(signals)
		return nil, err
	}
	t.register()
	go t.watch(signals)
	return t, nil
}

// registerTimeout bounds the call to the watcher (New runs on the UI thread before the main loop).
const registerTimeout = 5 * time.Second

// register announces the item to the watcher; harmless when there is none.
func (t *Tray) register() {
	ctx, cancel := context.WithTimeout(context.Background(), registerTimeout)
	defer cancel()
	call := t.conn.Object(watcherName, watcherPath).CallWithContext(ctx, watcherIface+".RegisterStatusNotifierItem", 0, t.name)
	if call.Err != nil {
		return
	}
	t.mu.Lock()
	if !t.registered {
		t.registered = true
		close(t.regCh)
	}
	t.mu.Unlock()
}

func (t *Tray) watch(signals chan *dbus.Signal) {
	defer t.conn.RemoveSignal(signals)
	for {
		select {
		case <-t.stop:
			return
		case sig := <-signals:
			if sig == nil {
				return
			}
			if sig.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(sig.Body) == 3 {
				if owner, _ := sig.Body[2].(string); owner != "" && sig.Body[0] == watcherName {
					go t.register() // the watcher (re)started: it forgot us
				}
			}
		}
	}
}

// Registered says whether a watcher has accepted the item.
func (t *Tray) Registered() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.registered
}

// WaitRegistered waits up to timeout for a watcher to accept the item.
func (t *Tray) WaitRegistered(timeout time.Duration) bool {
	select {
	case <-t.regCh:
		return true
	case <-time.After(timeout):
		return t.Registered()
	}
}

// SetMenu replaces the menu entries (the job items change while the app runs)
// and tells the host.
func (t *Tray) SetMenu(items []Item) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	// New ids for the new entries: a click the host sends from the old layout must find nothing,
	// never the entry that now sits at that position (it could be Quit).
	t.idBase += int32(len(t.items))
	t.items = append([]Item(nil), items...)
	t.revision++
	rev := t.revision
	t.mu.Unlock()
	_ = t.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
}

// SetTooltip changes the tooltip text.
func (t *Tray) SetTooltip(text string) {
	tooltip := struct {
		IconName string
		Pixmaps  []Pixmap
		Title    string
		Text     string
	}{"", []Pixmap{}, t.opts.Title, text}
	t.prop.SetMust(itemIface, "ToolTip", tooltip)
	_ = t.conn.Emit(itemPath, itemIface+".NewToolTip")
}

// SetStatus is "Active" (shown), "Passive" (hidden) or "NeedsAttention".
func (t *Tray) SetStatus(status string) {
	t.prop.SetMust(itemIface, "Status", status)
	_ = t.conn.Emit(itemPath, itemIface+".NewStatus", status)
}

// Close releases the name; the host drops the icon.
func (t *Tray) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.mu.Unlock()
	close(t.stop)
	_, _ = t.conn.ReleaseName(t.name)
	t.conn.Export(nil, itemPath, itemIface)
	t.conn.Export(nil, menuPath, menuIface)
}

func (t *Tray) item(id int32) (Item, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	index := int(id - t.idBase - 1)
	if index < 0 || index >= len(t.items) {
		return Item{}, false
	}
	return t.items[index], true
}

func (t *Tray) menuProps(it Item) map[string]dbus.Variant {
	props := map[string]dbus.Variant{}
	if it.Separator {
		props["type"] = dbus.MakeVariant("separator")
		return props
	}
	props["label"] = dbus.MakeVariant(it.Label)
	props["enabled"] = dbus.MakeVariant(!it.Disabled)
	props["visible"] = dbus.MakeVariant(true)
	return props
}

func filterProps(props map[string]dbus.Variant, names []string) map[string]dbus.Variant {
	if len(names) == 0 {
		return props
	}
	out := map[string]dbus.Variant{}
	for _, name := range names {
		if v, ok := props[name]; ok {
			out[name] = v
		}
	}
	return out
}

func run(f func()) {
	if f != nil {
		go f()
	}
}

// --- org.kde.StatusNotifierItem methods --------------------------------------
type sniMethods struct{ t *Tray }

func (m *sniMethods) Activate(x, y int32) *dbus.Error          { run(m.t.opts.OnActivate); return nil }
func (m *sniMethods) SecondaryActivate(x, y int32) *dbus.Error { run(m.t.opts.OnSecondary); return nil }
func (m *sniMethods) ContextMenu(x, y int32) *dbus.Error       { return nil }
func (m *sniMethods) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

// --- com.canonical.dbusmenu methods --------------------------------------------
type menuMethods struct{ t *Tray }

func (m *menuMethods) GetLayout(parent, depth int32, names []string) (uint32, layout, *dbus.Error) {
	m.t.mu.Lock()
	rev := m.t.revision
	items := append([]Item(nil), m.t.items...)
	base := m.t.idBase
	m.t.mu.Unlock()
	root := layout{ID: 0, Props: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, Children: []dbus.Variant{}}
	if parent != 0 {
		index := int(parent - base - 1)
		if index < 0 || index >= len(items) {
			return rev, layout{}, dbus.MakeFailedError(fmt.Errorf("no menu item %d", parent))
		}
		return rev, layout{ID: parent, Props: filterProps(m.t.menuProps(items[index]), names), Children: []dbus.Variant{}}, nil
	}
	if depth != 0 {
		for i, it := range items {
			root.Children = append(root.Children, dbus.MakeVariant(layout{ID: base + int32(i) + 1,
				Props: filterProps(m.t.menuProps(it), names), Children: []dbus.Variant{}}))
		}
	}
	return rev, root, nil
}

func (m *menuMethods) GetGroupProperties(ids []int32, names []string) ([]groupProps, *dbus.Error) {
	out := []groupProps{}
	for _, id := range ids {
		if id == 0 {
			out = append(out, groupProps{0, filterProps(map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}, names)})
		} else if it, ok := m.t.item(id); ok {
			out = append(out, groupProps{id, filterProps(m.t.menuProps(it), names)})
		}
	}
	return out, nil
}

func (m *menuMethods) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	it, ok := m.t.item(id)
	if !ok {
		return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("no menu item %d", id))
	}
	v, ok := m.t.menuProps(it)[name]
	if !ok {
		return dbus.Variant{}, dbus.MakeFailedError(errors.New("no property " + name))
	}
	return v, nil
}

func (m *menuMethods) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if eventID != "clicked" {
		return nil
	}
	it, ok := m.t.item(id)
	if !ok {
		return dbus.MakeFailedError(fmt.Errorf("no menu item %d", id))
	}
	if !it.Disabled && !it.Separator {
		run(it.OnClick)
	}
	return nil
}

func (m *menuMethods) EventGroup(events []struct {
	ID    int32
	Event string
	Data  dbus.Variant
	Time  uint32
}) ([]int32, *dbus.Error) {
	missing := []int32{}
	for _, e := range events {
		if _, ok := m.t.item(e.ID); !ok {
			missing = append(missing, e.ID)
			continue
		}
		_ = m.Event(e.ID, e.Event, e.Data, e.Time)
	}
	return missing, nil
}

func (m *menuMethods) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }

func (m *menuMethods) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}
