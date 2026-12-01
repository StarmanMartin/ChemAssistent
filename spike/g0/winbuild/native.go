package main

import (
	"errors"
	"unsafe"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

// textViewFromNative wraps a GtkTextView pointer (a GtkSourceView is one) the way
// gotk3's own constructors do: the struct embedding chain is exported.
func textViewFromNative(p unsafe.Pointer) (*gtk.TextView, error) {
	obj := glib.Take(p)
	if obj == nil {
		return nil, errors.New("cannot wrap the GtkSourceView")
	}
	return &gtk.TextView{Container: gtk.Container{Widget: gtk.Widget{InitiallyUnowned: glib.InitiallyUnowned{Object: obj}}}}, nil
}
