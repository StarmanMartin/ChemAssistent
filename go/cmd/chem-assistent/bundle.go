package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// The Windows bundle (go/build/windows/build.sh) is one flat folder: the exes and the DLLs of the
// MSYS2 prefix next to each other, plus share/ (schemas, icon themes, gtksourceview), lib/gdk-pixbuf-2.0
// (loaders and their cache), etc/ and skills/ (what settingsform.SkillsDir looks for next to the exe).
// These helpers are plain Go so that the unit test runs everywhere; bundle_windows.go applies them.

// bundleSchemas is the file that marks a folder as such a bundle.
var bundleSchemas = filepath.Join("share", "glib-2.0", "schemas", "gschemas.compiled")

// bundleRoot is the folder of the executable when it holds the compiled GSettings schemas (a
// development build, started from the source tree or MSYS2, has none: GTK then uses its own prefix).
func bundleRoot(exe string) (string, bool) {
	root := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(root, bundleSchemas)); err != nil {
		return "", false
	}
	return root, true
}

// loaderCachePath is where the rebased copy of loaders.cache goes (one per bundle folder).
func loaderCachePath(root string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(root)))
	return filepath.Join(os.TempDir(), "chem-assistent-pixbuf-"+hex.EncodeToString(sum[:4])+".cache")
}

// rebaseLoaderCache rewrites the module paths of a gdk-pixbuf loaders.cache onto root. The cache
// is written on the build machine (absolute MSYS2 paths, or paths relative to the prefix); what
// counts is the part from "lib/gdk-pixbuf-2.0/" on. Lines that are not a quoted module path
// (comments, the loader's description) stay as they are.
func rebaseLoaderCache(root, cache string) string {
	lines := strings.Split(cache, "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		if strings.Count(l, `"`) != 2 || !strings.HasPrefix(l, `"`) || !strings.HasSuffix(l, `"`) {
			lines[i] = l
			continue
		}
		p := strings.ReplaceAll(strings.ReplaceAll(l[1:len(l)-1], `\\`, "/"), `\`, "/")
		if at := strings.Index(p, "lib/gdk-pixbuf-2.0/"); at >= 0 {
			p = filepath.Join(root, filepath.FromSlash(p[at:]))
		} else if !filepath.IsAbs(filepath.FromSlash(p)) {
			p = filepath.Join(root, filepath.FromSlash(p))
		}
		lines[i] = `"` + strings.ReplaceAll(p, `\`, `\\`) + `"`
	}
	return strings.Join(lines, "\n")
}
