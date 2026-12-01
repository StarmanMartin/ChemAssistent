package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAbsoluteLoaderCache(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "loaders.cache")
	in := "# GdkPixbuf Image Loader Modules file\n\n" +
		`"C:\\other\\build\\lib\\gdk-pixbuf-2.0\\2.10.0\\loaders\\libpixbufloader-png.dll"` + "\n" +
		`"png" 5 "gdk-pixbuf" "PNG" "LGPL"` + "\n" + `"image/png" ""` + "\n" +
		`"lib\\gdk-pixbuf-2.0\\2.10.0\\loaders\\libpixbufloader-svg.dll"` + "\n"
	os.WriteFile(cache, []byte(in), 0o600)
	out, err := absoluteLoaderCache(root, cache)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	got := string(b)
	if !strings.Contains(got, `"png" 5 "gdk-pixbuf" "PNG" "LGPL"`) || !strings.Contains(got, `"image/png" ""`) {
		t.Fatalf("data lines changed:\n%s", got)
	}
	if strings.Contains(got, "other") || strings.Count(got, strings.ReplaceAll(root, `\`, `\\`)) != 2 {
		t.Fatalf("paths not rebased on %s:\n%s", root, got)
	}
}
