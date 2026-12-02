package gtkx

/*
#cgo pkg-config: gtk+-3.0
#include <stdint.h>
#include <gtk/gtk.h>

extern void caStatusActivate(uintptr_t handle);
extern void caStatusPopup(uintptr_t handle, guint button, guint time);

static void ca_status_activate(GtkStatusIcon *icon, gpointer user) { caStatusActivate((uintptr_t)user); }
static void ca_status_popup(GtkStatusIcon *icon, guint button, guint time, gpointer user) {
	caStatusPopup((uintptr_t)user, button, time);
}
// GtkStatusIcon is deprecated since GTK 3.14 but it is the Windows notification area icon (app.py's
// Gtk.StatusIcon); GTK 3 on Linux has it too (a system tray that speaks the old protocol).
static GtkStatusIcon *ca_status_new(GdkPixbuf *pixbuf, const char *tooltip, const char *title, uintptr_t handle) {
	G_GNUC_BEGIN_IGNORE_DEPRECATIONS
	GtkStatusIcon *icon = gtk_status_icon_new_from_pixbuf(pixbuf);
	gtk_status_icon_set_tooltip_text(icon, tooltip);
	gtk_status_icon_set_title(icon, title);
	g_signal_connect(icon, "activate", G_CALLBACK(ca_status_activate), (gpointer)handle);
	g_signal_connect(icon, "popup-menu", G_CALLBACK(ca_status_popup), (gpointer)handle);
	gtk_status_icon_set_visible(icon, TRUE);
	G_GNUC_END_IGNORE_DEPRECATIONS
	return icon;
}
static void ca_status_hide(GtkStatusIcon *icon) {
	G_GNUC_BEGIN_IGNORE_DEPRECATIONS
	gtk_status_icon_set_visible(icon, FALSE);
	G_GNUC_END_IGNORE_DEPRECATIONS
}
static int ca_status_visible(GtkStatusIcon *icon) {
	G_GNUC_BEGIN_IGNORE_DEPRECATIONS
	return gtk_status_icon_get_visible(icon);
	G_GNUC_END_IGNORE_DEPRECATIONS
}
// The menu opens at the pointer, like app.py's menu.popup(None, None, None, None, button, when).
static void ca_menu_popup(GtkWidget *menu, guint button, guint time) {
	G_GNUC_BEGIN_IGNORE_DEPRECATIONS
	gtk_menu_popup(GTK_MENU(menu), NULL, NULL, NULL, NULL, button, time);
	G_GNUC_END_IGNORE_DEPRECATIONS
}
*/
import "C"

import (
	"runtime/cgo"
	"unsafe"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
)

// StatusIcon is a Gtk.StatusIcon (the Windows notification-area icon). Main thread only.
type StatusIcon struct {
	icon   *C.GtkStatusIcon
	handle cgo.Handle
	cb     statusCallbacks
}

type statusCallbacks struct {
	activate func()
	popup    func(button, time uint32)
}

// NewStatusIcon shows an icon: activate runs on a left click, popup on the context-menu request
// (right click or the menu key) with the event's button and time (hand them to PopupMenu).
func NewStatusIcon(pixbuf *gdk.Pixbuf, tooltip, title string, activate func(), popup func(button, time uint32)) *StatusIcon {
	s := &StatusIcon{cb: statusCallbacks{activate: activate, popup: popup}}
	s.handle = cgo.NewHandle(&s.cb)
	cTooltip, cTitle := C.CString(tooltip), C.CString(title)
	defer C.free(unsafe.Pointer(cTooltip))
	defer C.free(unsafe.Pointer(cTitle))
	var pb *C.GdkPixbuf
	if pixbuf != nil {
		pb = (*C.GdkPixbuf)(ptr(pixbuf.Native()))
	}
	s.icon = C.ca_status_new(pb, cTooltip, cTitle, C.uintptr_t(s.handle))
	return s
}

// Visible reports whether the icon is shown.
func (s *StatusIcon) Visible() bool {
	return s != nil && s.icon != nil && C.ca_status_visible(s.icon) != 0
}

// Close hides the icon and drops it. The signal handlers stay connected to the finalized object only
// until GTK frees it; the callbacks are cleared first, so a late signal does nothing.
func (s *StatusIcon) Close() {
	if s == nil || s.icon == nil {
		return
	}
	s.cb = statusCallbacks{}
	C.ca_status_hide(s.icon)
	C.g_object_unref(C.gpointer(s.icon))
	s.icon = nil
}

// Activate and Popup run the callbacks as a click would (tests: no tray is there to click).
func (s *StatusIcon) Activate() {
	s.fire(func(c *statusCallbacks) {
		if c.activate != nil {
			c.activate()
		}
	})
}

// Popup is the context-menu request.
func (s *StatusIcon) Popup(button, time uint32) {
	s.fire(func(c *statusCallbacks) {
		if c.popup != nil {
			c.popup(button, time)
		}
	})
}

func (s *StatusIcon) fire(fn func(*statusCallbacks)) {
	if s != nil && s.icon != nil {
		fn(&s.cb)
	}
}

// PopupMenu opens a menu at the pointer.
func PopupMenu(menu *gtk.Menu, button, time uint32) {
	C.ca_menu_popup((*C.GtkWidget)(ptr(menu.Native())), C.guint(button), C.guint(time))
}

//export caStatusActivate
func caStatusActivate(handle C.uintptr_t) {
	if cb := cgo.Handle(handle).Value().(*statusCallbacks); cb.activate != nil {
		cb.activate()
	}
}

//export caStatusPopup
func caStatusPopup(handle C.uintptr_t, button, time C.guint) {
	if cb := cgo.Handle(handle).Value().(*statusCallbacks); cb.popup != nil {
		cb.popup(uint32(button), uint32(time))
	}
}
