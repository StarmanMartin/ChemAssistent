package ui

import (
	"errors"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tray"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// StatusTray is the Windows notification-area icon (app.py's _build_status_icon): a Gtk.StatusIcon with
// the same menu as the Linux top-bar item (tray.Item: Ask Chemotion…, New conversation, the job entries,
// Settings…, Quit). A left click runs OnActivate (Ask), a right click opens the menu. Linux uses the
// StatusNotifierItem of package tray; this type exists on every platform so that it is compiled and
// tested everywhere, but only Windows starts it.
type StatusTray struct {
	icon *gtkx.StatusIcon
	menu *gtk.Menu
	// items are what the menu was built from (tests read them).
	items    []tray.Item
	widgets  []*gtk.MenuItem // per item (nil for a separator)
	closed   bool
	activate func()
}

// StatusTrayOptions describe the icon.
type StatusTrayOptions struct {
	Title, Tooltip string
	// IconSize is the pixel size of the icon (app.py: 32).
	IconSize int
	// OnActivate is the left click.
	OnActivate func()
	Menu       []tray.Item
}

// NewStatusTray shows the icon. Call it on the main thread.
func NewStatusTray(o StatusTrayOptions) (*StatusTray, error) {
	size := o.IconSize
	if size <= 0 {
		size = 32
	}
	png, err := PanelIconPNG(size)
	if err != nil {
		return nil, err
	}
	pixbuf := pixbufFromPNG(png)
	if pixbuf == nil {
		return nil, errors.New("tray icon: cannot decode the icon")
	}
	t := &StatusTray{activate: o.OnActivate}
	t.setMenu(o.Menu)
	t.icon = gtkx.NewStatusIcon(pixbuf, o.Tooltip, o.Title,
		func() {
			if t.activate != nil {
				t.activate()
			}
		},
		func(button, time uint32) {
			if t.menu != nil {
				gtkx.PopupMenu(t.menu, button, time)
			}
		})
	return t, nil
}

// SetMenu replaces the menu (the job entries changed). It may be called from any goroutine.
func (t *StatusTray) SetMenu(items []tray.Item) {
	glib.IdleAdd(func() bool {
		if !t.closed {
			t.setMenu(items)
		}
		return false
	})
}

func (t *StatusTray) setMenu(items []tray.Item) {
	menu, err := gtk.MenuNew()
	if err != nil {
		return
	}
	var widgets []*gtk.MenuItem
	for _, it := range items {
		if it.Separator {
			sep, err := gtk.SeparatorMenuItemNew()
			if err != nil {
				continue
			}
			menu.Append(sep)
			widgets = append(widgets, nil)
		} else {
			item, err := gtk.MenuItemNewWithLabel(it.Label)
			if err != nil {
				continue
			}
			item.SetSensitive(!it.Disabled)
			if fn := it.OnClick; fn != nil && !it.Disabled {
				item.Connect("activate", func() { fn() })
			}
			menu.Append(item)
			widgets = append(widgets, item)
		}
	}
	menu.ShowAll()
	t.menu, t.items, t.widgets = menu, items, widgets
}

// Items are the entries the menu shows (tests).
func (t *StatusTray) Items() []tray.Item { return t.items }

// Activate and Popup act as a click (tests: nothing clicks the icon on a test display).
func (t *StatusTray) Activate() { t.icon.Activate() }

// Popup is a right click.
func (t *StatusTray) Popup() { t.icon.Popup(3, 0) }

// Visible reports whether the icon is shown.
func (t *StatusTray) Visible() bool { return t.icon.Visible() }

// Click runs the menu entry with this label (tests; the entry's own activate).
func (t *StatusTray) Click(label string) bool {
	for i, it := range t.items {
		if it.Label == label && !it.Disabled && it.OnClick != nil && t.widgets[i] != nil {
			t.widgets[i].Emit("activate", glib.TYPE_NONE)
			return true
		}
	}
	return false
}

// Close removes the icon.
func (t *StatusTray) Close() {
	if t == nil || t.closed {
		return
	}
	t.closed = true
	t.icon.Close()
}
