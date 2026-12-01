// Package gtkx holds the few GTK/GDK calls gotk3 v0.6.4 does not bind and the
// spike needs: Pango markup validation, window screenshots, the X server time,
// SVG rendering, GDK backend detection. Main thread only (except where noted).
package gtkx

/*
#cgo pkg-config: gtk+-3.0
#include <stdlib.h>
#include <gtk/gtk.h>
#include <gdk/gdkx.h>

static int ca_parse_markup(const char *s, char **msg) {
	GError *err = NULL;
	if (pango_parse_markup(s, -1, 0, NULL, NULL, NULL, &err)) return 1;
	*msg = g_strdup(err ? err->message : "invalid markup");
	if (err) g_error_free(err);
	return 0;
}
static int ca_window_png(GdkWindow *w, const char *path, char **msg) {
	int width = gdk_window_get_width(w), height = gdk_window_get_height(w);
	GdkPixbuf *pb = gdk_pixbuf_get_from_window(w, 0, 0, width, height);
	if (!pb) { *msg = g_strdup("gdk_pixbuf_get_from_window returned NULL"); return 0; }
	GError *err = NULL;
	int ok = gdk_pixbuf_save(pb, path, "png", &err, NULL);
	if (!ok) { *msg = g_strdup(err ? err->message : "save failed"); if (err) g_error_free(err); }
	g_object_unref(pb);
	return ok;
}
static unsigned int ca_server_time(GdkWindow *w) {
	if (w && GDK_IS_X11_WINDOW(w)) return gdk_x11_get_server_time(w);
	return 0;
}
static const char *ca_display_type(void) {
	GdkDisplay *d = gdk_display_get_default();
	return d ? G_OBJECT_TYPE_NAME(d) : "";
}
static int ca_svg_png(const unsigned char *data, size_t len, int size, char **out, gsize *outlen, char **msg) {
	GInputStream *in = g_memory_input_stream_new_from_data(data, len, NULL);
	GError *err = NULL;
	GdkPixbuf *pb = gdk_pixbuf_new_from_stream_at_scale(in, size, size, TRUE, NULL, &err);
	g_object_unref(in);
	if (!pb) { *msg = g_strdup(err ? err->message : "svg load failed"); if (err) g_error_free(err); return 0; }
	int ok = gdk_pixbuf_save_to_buffer(pb, out, outlen, "png", &err, NULL);
	if (!ok) { *msg = g_strdup(err ? err->message : "png failed"); if (err) g_error_free(err); }
	g_object_unref(pb);
	return ok;
}
*/
import "C"

import (
	"errors"
	"unsafe"

	"github.com/gotk3/gotk3/gdk"
)

func takeErr(msg *C.char) error {
	defer C.g_free(C.gpointer(msg))
	return errors.New(C.GoString(msg))
}

// ValidMarkup checks s with pango_parse_markup, like app.py's set_markdown().
// It needs no display and is safe to call from any goroutine.
func ValidMarkup(s string) error {
	cs := C.CString(s)
	defer C.free(unsafe.Pointer(cs))
	var msg *C.char
	if C.ca_parse_markup(cs, &msg) == 0 {
		return takeErr(msg)
	}
	return nil
}

// WindowPNG writes a screenshot of the GDK window (the app's own window) to path.
func WindowPNG(w *gdk.Window, path string) error {
	cs := C.CString(path)
	defer C.free(unsafe.Pointer(cs))
	var msg *C.char
	if C.ca_window_png((*C.GdkWindow)(ptr(w.Native())), cs, &msg) == 0 {
		return takeErr(msg)
	}
	return nil
}

// ServerTime is gdk_x11_get_server_time of an X11 window, 0 on other backends.
// Menu activations that arrive over D-Bus have no event time; this is the
// timestamp the window manager accepts for focusing (app.py server_time()).
func ServerTime(w *gdk.Window) uint32 {
	if w == nil {
		return 0
	}
	return uint32(C.ca_server_time((*C.GdkWindow)(ptr(w.Native()))))
}

// DisplayType is the GObject type name of the default display
// ("GdkX11Display", "GdkWaylandDisplay", "GdkWin32Display", ...).
func DisplayType() string { return C.GoString(C.ca_display_type()) }

// SVGToPNG renders SVG data to a size x size PNG with gdk-pixbuf (librsvg loader).
func SVGToPNG(svg []byte, size int) ([]byte, error) {
	var out *C.char
	var n C.gsize
	var msg *C.char
	if C.ca_svg_png((*C.uchar)(unsafe.Pointer(&svg[0])), C.size_t(len(svg)), C.int(size), &out, &n, &msg) == 0 {
		return nil, takeErr(msg)
	}
	defer C.g_free(C.gpointer(out))
	return C.GoBytes(unsafe.Pointer(out), C.int(n)), nil
}

// ptr turns the uintptr gotk3 gives for a native object into an unsafe.Pointer
// (the object is kept alive by its Go wrapper; go vet rejects the direct conversion).
func ptr(n uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&n)) }
