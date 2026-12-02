// Package gtksource is a small cgo wrapper for GtkSourceView 4 on top of
// gotk3: a Buffer with a language and a style scheme, and a View. gotk3 has no
// GtkSourceView binding. The View embeds *gtk.TextView and the Buffer
// *gtk.TextBuffer, so everything gotk3 offers for those (SetText, GetText,
// SetEditable, Add to containers, ...) works.
//
// Like gotk3 itself, use it only on the GTK main thread.
package gtksource

/*
#cgo pkg-config: gtksourceview-4
#include <stdlib.h>
#include <gtksourceview/gtksource.h>

static GtkSourceBuffer *ca_buffer_new(void) { return gtk_source_buffer_new(NULL); }
static GtkWidget *ca_view_new(GtkSourceBuffer *b) { return gtk_source_view_new_with_buffer(b); }
static GtkSourceBuffer *ca_view_buffer(GtkWidget *v) {
	return GTK_SOURCE_BUFFER(gtk_text_view_get_buffer(GTK_TEXT_VIEW(v)));
}
static int ca_set_language(GtkSourceBuffer *b, const char *id) {
	GtkSourceLanguage *l = gtk_source_language_manager_get_language(gtk_source_language_manager_get_default(), id);
	if (!l) return 0;
	gtk_source_buffer_set_language(b, l);
	return 1;
}
static int ca_set_scheme(GtkSourceBuffer *b, const char *id) {
	GtkSourceStyleScheme *s = gtk_source_style_scheme_manager_get_scheme(gtk_source_style_scheme_manager_get_default(), id);
	if (!s) return 0;
	gtk_source_buffer_set_style_scheme(b, s);
	return 1;
}
static void ca_view_opts(GtkWidget *v, int numbers, int indent, int spaces, int tab, int hl) {
	GtkSourceView *s = GTK_SOURCE_VIEW(v);
	gtk_source_view_set_show_line_numbers(s, numbers);
	gtk_source_view_set_auto_indent(s, indent);
	gtk_source_view_set_insert_spaces_instead_of_tabs(s, spaces);
	gtk_source_view_set_tab_width(s, tab);
	gtk_source_view_set_highlight_current_line(s, hl);
}
static char **ca_languages(void) {
	return (char **)gtk_source_language_manager_get_language_ids(gtk_source_language_manager_get_default());
}
static char **ca_schemes(void) {
	return (char **)gtk_source_style_scheme_manager_get_scheme_ids(gtk_source_style_scheme_manager_get_default());
}
static void ca_search_path(const char *dir, int styles) {
	if (styles) {
		GtkSourceStyleSchemeManager *m = gtk_source_style_scheme_manager_get_default();
		gtk_source_style_scheme_manager_append_search_path(m, dir);
	} else {
		GtkSourceLanguageManager *m = gtk_source_language_manager_get_default();
		const gchar * const *old = gtk_source_language_manager_get_search_path(m);
		int n = 0; while (old && old[n]) n++;
		gchar **paths = g_new0(gchar *, n + 2);
		for (int i = 0; i < n; i++) paths[i] = (gchar *)old[i];
		paths[n] = (gchar *)dir;
		gtk_source_language_manager_set_search_path(m, paths);
		g_free(paths);
	}
}
*/
import "C"

import (
	"unsafe"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// Buffer is a GtkSourceBuffer.
type Buffer struct{ *gtk.TextBuffer }

// View is a GtkSourceView.
type View struct{ *gtk.TextView }

// NewBuffer creates an empty buffer.
func NewBuffer() *Buffer {
	c := C.ca_buffer_new()
	// gtk_source_buffer_new returns a full, non-floating reference: Take would add a second one (a leak).
	obj := glib.AssumeOwnership(unsafe.Pointer(c))
	return &Buffer{&gtk.TextBuffer{Object: obj}}
}

// NewView creates a view of buf (nil: a new buffer) with editor defaults:
// line numbers, auto indent, 4 spaces per tab, current line highlighted.
func NewView(buf *Buffer) *View {
	if buf == nil {
		buf = NewBuffer()
	}
	w := C.ca_view_new((*C.GtkSourceBuffer)(ptr(buf.Object.Native())))
	obj := glib.Take(unsafe.Pointer(w))
	v := &View{&gtk.TextView{Container: gtk.Container{Widget: gtk.Widget{InitiallyUnowned: glib.InitiallyUnowned{Object: obj}}}}}
	C.ca_view_opts(w, 1, 1, 1, 4, 1)
	return v
}

// Buffer is the view's buffer.
func (v *View) Buffer() *Buffer {
	b := C.ca_view_buffer((*C.GtkWidget)(ptr(v.TextView.Native())))
	obj := glib.Take(unsafe.Pointer(b))
	return &Buffer{&gtk.TextBuffer{Object: obj}}
}

// SetLanguage selects a GtkSourceView language by id ("python"); false when unknown.
func (b *Buffer) SetLanguage(id string) bool {
	cs := C.CString(id)
	defer C.free(unsafe.Pointer(cs))
	return C.ca_set_language((*C.GtkSourceBuffer)(ptr(b.Object.Native())), cs) != 0
}

// SetStyleScheme selects a style scheme by id ("oblivion", "classic"); false when unknown.
func (b *Buffer) SetStyleScheme(id string) bool {
	cs := C.CString(id)
	defer C.free(unsafe.Pointer(cs))
	return C.ca_set_scheme((*C.GtkSourceBuffer)(ptr(b.Object.Native())), cs) != 0
}

// Text is the whole buffer content.
func (b *Buffer) Text() string {
	s, _ := b.TextBuffer.GetText(b.TextBuffer.GetStartIter(), b.TextBuffer.GetEndIter(), true)
	return s
}

// SetText replaces the whole content.
func (b *Buffer) SetText(text string) { b.TextBuffer.SetText(text) }

// SetOptions sets line numbers, tab width and current-line highlight.
func (v *View) SetOptions(lineNumbers bool, tabWidth uint, highlightLine bool) {
	b2i := func(b bool) C.int {
		if b {
			return 1
		}
		return 0
	}
	C.ca_view_opts((*C.GtkWidget)(ptr(v.TextView.Native())), b2i(lineNumbers), 1, 1, C.int(tabWidth), b2i(highlightLine))
}

// AddSearchPath makes GtkSourceView find language specs (dir containing
// "language-specs"/*.lang) or, with styles, style schemes (dir of *.xml). For
// a bundled Windows install; on Linux the system paths are used.
func AddSearchPath(dir string, styles bool) {
	cs := C.CString(dir)
	// not freed: GtkSourceView keeps the pointer for languages
	s := C.int(0)
	if styles {
		s = 1
	}
	C.ca_search_path(cs, s)
}

func strv(p **C.char) []string {
	var out []string
	for ; p != nil && *p != nil; p = (**C.char)(unsafe.Add(unsafe.Pointer(p), unsafe.Sizeof(uintptr(0)))) {
		out = append(out, C.GoString(*p))
	}
	return out
}

// Languages lists the language ids GtkSourceView knows.
func Languages() []string { return strv(C.ca_languages()) }

// StyleSchemes lists the style scheme ids GtkSourceView knows.
func StyleSchemes() []string { return strv(C.ca_schemes()) }

// ptr turns the uintptr gotk3 gives for a native object into an unsafe.Pointer
// (the object is kept alive by its Go wrapper; go vet rejects the direct conversion).
func ptr(n uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&n)) }
