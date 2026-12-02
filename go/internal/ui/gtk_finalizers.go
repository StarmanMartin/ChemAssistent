package ui

import "github.com/gotk3/gotk3/glib"

// gotk3 runs the finalizers of its Go wrappers (unref, free) on the garbage collector's goroutine, a thread
// GTK is not safe on: with many widgets coming and going (the Details panel rebuilds its content on every
// selection) that corrupted GTK's state now and then (css value assertions, double unrefs). The finalizers
// are handed to the main loop instead (g_idle_add is thread safe).
func init() {
	glib.FinalizerStrategy = func(f glib.Finalizer) {
		glib.IdleAdd(func() bool { f(); return false })
	}
}
