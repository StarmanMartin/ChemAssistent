//go:build windows

package main

/*
#cgo pkg-config: glib-2.0
#include <glib.h>
#include <stdlib.h>
*/
import "C"

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// init points GTK at the data of the bundle folder before main calls gtk.Init (package
// initialization of the main package runs first, and GLib reads XDG_DATA_DIRS and
// GSETTINGS_SCHEMA_DIR lazily). A copy of the bundle can be moved anywhere: nothing refers to the
// build machine. Without bundle files (a development build) it does nothing.
func init() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	root, ok := bundleRoot(exe)
	if !ok {
		return
	}
	// GLib loads the pixbuf loaders and GIO modules with an altered search path that leaves out
	// the application folder, where their dependencies (librsvg's DLLs) are.
	if err := windows.SetDllDirectory(root); err != nil {
		log.Printf("bundle: SetDllDirectory: %v", err)
	}
	// g_setenv: on Windows the C runtime's environment that GLib reads is not the one os.Setenv changes.
	gsetenv("GSETTINGS_SCHEMA_DIR", filepath.Join(root, "share", "glib-2.0", "schemas"))
	gsetenv("XDG_DATA_DIRS", filepath.Join(root, "share"))
	gsetenv("GTK_DATA_PREFIX", root)
	gsetenv("GTK_EXE_PREFIX", root)
	gsetenv("GTK_PATH", root)
	gsetenv("GTK_IM_MODULE", "gtk-im-context-simple") // no input method modules
	cache := filepath.Join(root, "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders.cache")
	data, err := os.ReadFile(cache)
	if err != nil {
		log.Printf("bundle: %v", err)
		return
	}
	rebased := loaderCachePath(root)
	if err := writeLoaderCache(rebased, []byte(rebaseLoaderCache(root, string(data)))); err != nil {
		log.Printf("bundle: %v", err)
		return
	}
	gsetenv("GDK_PIXBUF_MODULE_FILE", rebased)
}

// writeLoaderCache writes the shared rebased cache only when it changed, and then atomically: every exe
// of the bundle (app, settings, console subcommands, the CLI agents' mcp-bridge) runs init, and an
// in-place rewrite could hand a GTK process that is reading it at that moment a truncated file.
func writeLoaderCache(file string, content []byte) error {
	if old, err := os.ReadFile(file); err == nil && bytes.Equal(old, content) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(content)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = paths.Replace(tmp.Name(), file)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
	}
	return werr
}

func gsetenv(k, v string) {
	ck, cv := C.CString(k), C.CString(v)
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cv))
	C.g_setenv(ck, cv, 1)
}
