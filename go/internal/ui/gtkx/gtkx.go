// Package gtkx holds the few GTK/GDK calls gotk3 does not bind and the app needs: Pango
// markup validation, window screenshots, the X server time, SVG rendering, GDK backend
// detection. Main thread only (except ValidMarkup).
package gtkx

/*
#cgo pkg-config: gtk+-3.0
#cgo !windows pkg-config: gdk-x11-3.0
#include <stdlib.h>
#include <stdint.h>
#include <gtk/gtk.h>
#ifndef _WIN32
#include <gdk/gdkx.h>
#endif

extern void caDropGo(uintptr_t handle, char **uris);

static void ca_on_drop(GtkWidget *w, GdkDragContext *ctx, gint x, gint y, GtkSelectionData *data,
		guint info, guint time, gpointer user) {
	gchar **uris = gtk_selection_data_get_uris(data);
	if (uris) caDropGo((uintptr_t)user, uris);
	g_strfreev(uris);
	gtk_drag_finish(ctx, uris != NULL, FALSE, time);
}
static void ca_accept_uri_drops(GtkWidget *w, uintptr_t handle) {
	gtk_drag_dest_set(w, GTK_DEST_DEFAULT_ALL, NULL, 0, GDK_ACTION_COPY);
	gtk_drag_dest_add_uri_targets(w);
	g_signal_connect(w, "drag-data-received", G_CALLBACK(ca_on_drop), (gpointer)handle);
}
static int ca_press_key(GtkWidget *w, guint keyval, guint state) {
	GdkWindow *win = gtk_widget_get_window(w);
	if (!win) return -1;
	GdkEvent *ev = gdk_event_new(GDK_KEY_PRESS);
	ev->key.window = g_object_ref(win);
	ev->key.send_event = TRUE;
	ev->key.time = GDK_CURRENT_TIME;
	ev->key.state = state;
	ev->key.keyval = keyval;
	GdkSeat *seat = gdk_display_get_default_seat(gdk_window_get_display(win));
	gdk_event_set_device(ev, gdk_seat_get_keyboard(seat));
	int handled = gtk_widget_event(w, ev);
	gdk_event_free(ev);
	return handled;
}
static void ca_drag_dest_unset(GtkWidget *w) { gtk_drag_dest_unset(w); }
static int ca_show_uri(const char *uri, char **msg) {
	GError *err = NULL;
	if (gtk_show_uri_on_window(NULL, uri, GDK_CURRENT_TIME, &err)) return 1;
	*msg = g_strdup(err ? err->message : "cannot open");
	if (err) g_error_free(err);
	return 0;
}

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
#ifndef _WIN32
	if (w && GDK_IS_X11_WINDOW(w)) return gdk_x11_get_server_time(w);
#endif
	return 0;
}
// 1 = on the current desktop (or sticky, or not knowable: not X11, no EWMH desktops), 0 = elsewhere.
static int ca_on_current_desktop(GdkWindow *w) {
#ifndef _WIN32
	if (w && GDK_IS_X11_WINDOW(w)) {
		guint32 desk = gdk_x11_window_get_desktop(w);
		guint32 cur = gdk_x11_screen_get_current_desktop(gdk_window_get_screen(w));
		if (desk == 0xFFFFFFFF || cur == 0xFFFFFFFF) return 1;
		return desk == cur;
	}
#endif
	return 1;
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
	"net/url"
	"runtime"
	"runtime/cgo"
	"strings"
	"unsafe"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/gtk"
)

func takeErr(msg *C.char) error {
	defer C.g_free(C.gpointer(msg))
	return errors.New(C.GoString(msg))
}

// ValidMarkup checks s with pango_parse_markup, like app.py's set_markdown() (GtkLabel's <a> is unknown to plain Pango:
// check markdown.CheckableMarkup(markup)).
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

// Iconified reports whether the GDK window is minimized (GDK_WINDOW_STATE_ICONIFIED).
func Iconified(w *gdk.Window) bool {
	if w == nil {
		return false
	}
	return C.gdk_window_get_state((*C.GdkWindow)(ptr(w.Native())))&C.GDK_WINDOW_STATE_ICONIFIED != 0
}

// OnCurrentDesktop reports whether the window is on the workspace the user sees (X11 EWMH desktops;
// true when sticky, when it cannot be known, and on other backends).
func OnCurrentDesktop(w *gdk.Window) bool {
	if w == nil {
		return true
	}
	return C.ca_on_current_desktop((*C.GdkWindow)(ptr(w.Native()))) != 0
}

// DisplayType is the GObject type name of the default display
// ("GdkX11Display", "GdkWaylandDisplay", "GdkWin32Display", ...).
func DisplayType() string { return C.GoString(C.ca_display_type()) }

// SVGToPNG renders SVG data to a size x size PNG with gdk-pixbuf (librsvg loader).
func SVGToPNG(svg []byte, size int) ([]byte, error) {
	if len(svg) == 0 {
		return nil, errors.New("empty SVG")
	}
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

//export caDropGo
func caDropGo(handle C.uintptr_t, uris **C.char) {
	fn := cgo.Handle(handle).Value().(func([]string))
	var paths []string
	for p := uris; p != nil && *p != nil; p = (**C.char)(unsafe.Add(unsafe.Pointer(p), unsafe.Sizeof(uintptr(0)))) {
		if path := FileURIPath(C.GoString(*p)); path != "" {
			paths = append(paths, path)
		}
	}
	fn(paths)
}

// AcceptFileDrops makes w a drop target for files (text/uri-list); fn gets their local paths
// on the main thread (app.py's Attachments.accept_drops). The handler lives as long as the
// process (one per widget, a few bytes).
func AcceptFileDrops(w gtk.IWidget, fn func(paths []string)) {
	h := cgo.NewHandle(fn)
	C.ca_accept_uri_drops((*C.GtkWidget)(ptr(w.ToWidget().Native())), C.uintptr_t(h))
}

// DragDestUnset removes w's own drop handling (a text view or entry inserts dropped URIs as text).
func DragDestUnset(w gtk.IWidget) {
	C.ca_drag_dest_unset((*C.GtkWidget)(ptr(w.ToWidget().Native())))
}

// FileURIPath is the local path of a file: URI ("" for other URIs).
func FileURIPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return p
}

// FileURI is the file: URI of an absolute path (pathlib.Path.as_uri()).
func FileURI(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

// ShowURI opens a URL or file URI with the system's default program (gtk_show_uri_on_window).
func ShowURI(uri string) error {
	cs := C.CString(uri)
	defer C.free(unsafe.Pointer(cs))
	var msg *C.char
	if C.ca_show_uri(cs, &msg) == 0 {
		return takeErr(msg)
	}
	return nil
}

// PressKey sends a key press (GDK keyval, modifier state) to a realized widget and reports
// whether it was handled; for tests that drive the UI without a user. -1: not realized.
func PressKey(w gtk.IWidget, keyval, state uint) int {
	return int(C.ca_press_key((*C.GtkWidget)(ptr(w.ToWidget().Native())), C.guint(keyval), C.guint(state)))
}
