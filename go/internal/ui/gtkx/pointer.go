package gtkx

/*
#cgo pkg-config: gtk+-3.0
#include <gtk/gtk.h>

static int ca_button1_held(GdkWindow *win) {
	GdkSeat *seat = gdk_display_get_default_seat(gdk_window_get_display(win));
	GdkDevice *pointer = seat ? gdk_seat_get_pointer(seat) : NULL;
	if (!pointer) return 0;
	GdkModifierType mask = 0;
	gdk_window_get_device_position(win, pointer, NULL, NULL, &mask);
	return (mask & GDK_BUTTON1_MASK) != 0;
}
*/
import "C"

import "github.com/gotk3/gotk3/gdk"

// Button1Held reports whether the pointer's button 1 is down, read from the pointer itself (GTK 3's pane
// gestures may swallow the button events). gotk3's Window.GetDevicePosition wraps a NULL window it returns
// when the pointer is elsewhere and unrefs it again from a finalizer, which logs a GLib critical.
func Button1Held(w *gdk.Window) bool {
	if w == nil {
		return false
	}
	return C.ca_button1_held((*C.GdkWindow)(ptr(w.Native()))) != 0
}
