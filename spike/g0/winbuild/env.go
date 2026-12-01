package main

/*
#include <glib.h>
#include <stdlib.h>
*/
import "C"

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// setenv goes through g_setenv: on Windows the C runtime's environment that GLib reads is
// not the one Go's os.Setenv changes.
func setenv(k, v string) {
	ck, cv := C.CString(k), C.CString(v)
	defer C.free(unsafe.Pointer(ck))
	defer C.free(unsafe.Pointer(cv))
	C.g_setenv(ck, cv, 1)
}

// setupBundle points GTK at the data folders of a bundle laid out as
//
//	<root>/bin/<exe, DLLs>, <root>/share, <root>/lib/gdk-pixbuf-2.0, <root>/etc
//
// It does nothing when the exe does not sit in such a bundle (a development build).
// Returns a note for the self-test log.
func setupBundle() string {
	exe, err := os.Executable()
	if err != nil {
		return "no executable path"
	}
	root := filepath.Dir(filepath.Dir(exe))
	schemas := filepath.Join(root, "share", "glib-2.0", "schemas")
	if _, err := os.Stat(filepath.Join(schemas, "gschemas.compiled")); err != nil {
		return "not a bundle (no compiled schemas next to bin/)"
	}
	setenv("GSETTINGS_SCHEMA_DIR", schemas)
	setenv("XDG_DATA_DIRS", filepath.Join(root, "share"))
	setenv("GTK_DATA_PREFIX", root)
	setenv("GTK_EXE_PREFIX", root)
	setenv("GTK_PATH", root)
	// No input method modules, no system theme probing beyond the bundle.
	setenv("GTK_IM_MODULE", "gtk-im-context-simple")
	note := "bundle " + root
	cache := filepath.Join(root, "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders.cache")
	if abs, err := absoluteLoaderCache(root, cache); err == nil {
		setenv("GDK_PIXBUF_MODULE_FILE", abs)
		note += "; pixbuf cache " + abs
	} else {
		note += "; pixbuf cache: " + err.Error()
	}
	return note
}

// absoluteLoaderCache rewrites loaders.cache with absolute module paths into a temp file:
// the cache the build step writes has paths relative to the bundle root.
func absoluteLoaderCache(root, cache string) (string, error) {
	data, err := os.ReadFile(cache)
	if err != nil {
		return "", err
	}
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		if strings.Count(l, `"`) != 2 || !strings.HasPrefix(l, `"`) || !strings.HasSuffix(l, `"`) {
			continue
		}
		p := filepath.FromSlash(strings.ReplaceAll(strings.ReplaceAll(l[1:len(l)-1], `\\`, "/"), `\`, "/"))
		// The cache was written on the build machine: keep what follows lib/gdk-pixbuf-2.0,
		// whether the build step left absolute or relative paths.
		if i := strings.Index(filepath.ToSlash(p), "lib/gdk-pixbuf-2.0/"); i >= 0 {
			p = filepath.Join(root, filepath.FromSlash(filepath.ToSlash(p)[i:]))
		} else if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		lines[i] = `"` + strings.ReplaceAll(p, `\`, `\\`) + `"`
	}
	out := filepath.Join(os.TempDir(), "chemassistent-spike-loaders.cache")
	return out, os.WriteFile(out, []byte(strings.Join(lines, "\n")), 0o600)
}
