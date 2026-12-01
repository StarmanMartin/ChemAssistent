package main

/*
#cgo pkg-config: gtksourceview-4
#include <gtksourceview/gtksource.h>

static GtkWidget *ca_source_view_new(void) { return gtk_source_view_new(); }
static GtkSourceBuffer *ca_source_buffer(GtkWidget *w) {
	return GTK_SOURCE_BUFFER(gtk_text_view_get_buffer(GTK_TEXT_VIEW(w)));
}
static int ca_set_language(GtkWidget *w, const char *id) {
	GtkSourceLanguageManager *lm = gtk_source_language_manager_get_default();
	GtkSourceLanguage *lang = gtk_source_language_manager_get_language(lm, id);
	if (!lang) return 0;
	gtk_source_buffer_set_language(ca_source_buffer(w), lang);
	gtk_source_buffer_set_highlight_syntax(ca_source_buffer(w), TRUE);
	return 1;
}
static int ca_set_scheme(GtkWidget *w, const char *id) {
	GtkSourceStyleSchemeManager *sm = gtk_source_style_scheme_manager_get_default();
	GtkSourceStyleScheme *s = gtk_source_style_scheme_manager_get_scheme(sm, id);
	if (!s) return 0;
	gtk_source_buffer_set_style_scheme(ca_source_buffer(w), s);
	return 1;
}
*/
import "C"

import (
	"errors"
	"unsafe"

	"github.com/gotk3/gotk3/gtk"
)

// SourceView is a GtkSourceView 4 widget; the text goes through the embedded *gtk.TextBuffer.
type SourceView struct {
	*gtk.TextView
	w *C.GtkWidget
}

// NewSourceView creates a GtkSourceView with line numbers.
func NewSourceView() (*SourceView, error) {
	w := C.ca_source_view_new()
	if w == nil {
		return nil, errors.New("gtk_source_view_new failed")
	}
	// Wrap the native pointer in a gtk.TextView (the widget is a GtkTextView).
	tv, err := textViewFromNative(unsafe.Pointer(w))
	if err != nil {
		return nil, err
	}
	C.gtk_source_view_set_show_line_numbers((*C.GtkSourceView)(unsafe.Pointer(w)), C.TRUE)
	return &SourceView{TextView: tv, w: w}, nil
}

func (s *SourceView) widget() *C.GtkWidget { return s.w }

// SetLanguage selects a language id ("python3"); false when the language-specs lack it.
func (s *SourceView) SetLanguage(id string) bool {
	c := C.CString(id)
	defer C.free(unsafe.Pointer(c))
	return C.ca_set_language(s.widget(), c) != 0
}

// SetScheme selects a style scheme id ("classic", "oblivion", ...).
func (s *SourceView) SetScheme(id string) bool {
	c := C.CString(id)
	defer C.free(unsafe.Pointer(c))
	return C.ca_set_scheme(s.widget(), c) != 0
}

// LanguageName returns the id of the buffer's language ("" if none).
func (s *SourceView) LanguageName() string {
	l := C.gtk_source_buffer_get_language(C.ca_source_buffer(s.widget()))
	if l == nil {
		return ""
	}
	return C.GoString(C.gtk_source_language_get_id(l))
}
