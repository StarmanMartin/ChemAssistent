package ui

import (
	"log"
	"os/exec"
	"runtime"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// OpenURL opens a URL or file URI in the system's program; replaceable (tests, round 2).
var OpenURL = func(uri string) {
	if err := gtkx.ShowURI(uri); err != nil {
		log.Printf("cannot open %s: %v", uri, err)
		if runtime.GOOS == "linux" {
			_ = exec.Command("xdg-open", uri).Start()
		}
	}
}

func addClass(w gtk.IWidget, css string) {
	if css == "" {
		return
	}
	if sc, err := w.ToWidget().GetStyleContext(); err == nil {
		sc.AddClass(css)
	}
}

// newLabel is app.py's label(): left aligned, wrapped by word then character.
func newLabel(text, css string, wrap, selectable bool) *gtk.Label {
	l, _ := gtk.LabelNew(text)
	l.SetXAlign(0)
	l.SetLineWrap(wrap)
	l.SetLineWrapMode(pango.WRAP_WORD_CHAR)
	l.SetSelectable(selectable)
	addClass(l, css)
	return l
}

func newBox(o gtk.Orientation, spacing int) *gtk.Box {
	b, _ := gtk.BoxNew(o, spacing)
	return b
}

func icon(name string) *gtk.Image {
	i, _ := gtk.ImageNewFromIconName(name, gtk.ICON_SIZE_MENU)
	return i
}

// iconButton is a flat button with an icon (app.py's icon_button).
func iconButton(iconName, tooltip string, callback func()) *gtk.Button {
	b, _ := gtk.ButtonNewFromIconName(iconName, gtk.ICON_SIZE_BUTTON)
	b.SetRelief(gtk.RELIEF_NONE)
	b.SetTooltipText(tooltip)
	b.Connect("clicked", func() { callback() })
	return b
}

// MenuRow is a row of MenuPopover: Callback nil = greyed out, Separator = a rule, Active
// non-nil = a radio entry.
type MenuRow struct {
	Label     string
	Callback  func()
	Active    *bool
	Separator bool
}

// MenuPopover gives button a popover menu (app.py's menu_popover). A popover, not a Gtk.Menu:
// on Wayland GDK refuses to map a menu while the button's tooltip is the topmost popup and the
// menu's grab then freezes the window. The callback runs on idle (it may rebuild the popover).
func MenuPopover(button *gtk.MenuButton, rows []MenuRow) {
	box := newBox(gtk.ORIENTATION_VERTICAL, 0)
	box.SetBorderWidth(6)
	pop, _ := gtk.PopoverNew(button)
	for _, row := range rows {
		if row.Separator {
			sep, _ := gtk.SeparatorNew(gtk.ORIENTATION_HORIZONTAL)
			sep.SetMarginTop(4)
			sep.SetMarginBottom(4)
			box.PackStart(sep, false, false, 0)
			continue
		}
		item, _ := gtk.ModelButtonNew()
		_ = item.SetProperty("text", row.Label)
		if row.Active != nil {
			_ = item.SetProperty("role", int(gtk.BUTTON_ROLE_RADIO))
			_ = item.SetProperty("active", *row.Active)
		}
		item.SetSensitive(row.Callback != nil)
		if cb := row.Callback; cb != nil {
			item.Connect("clicked", func() {
				pop.Popdown()
				glib.IdleAdd(func() bool { cb(); return false })
			})
		}
		box.PackStart(item, false, false, 0)
	}
	box.ShowAll()
	pop.Add(box)
	button.SetPopover(pop)
}
