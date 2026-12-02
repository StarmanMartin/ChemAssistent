package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRebaseLoaderCache(t *testing.T) {
	root := filepath.Join(t.TempDir(), "app")
	in := strings.Join([]string{
		"# GdkPixbuf Image Loader Modules file",
		`"C:\\msys64\\ucrt64\\lib\\gdk-pixbuf-2.0\\2.10.0\\loaders\\pixbufloader_svg.dll"`,
		`"svg" 6 "librsvg" "Scalable Vector Graphics" "LGPL"`,
		`"lib\\gdk-pixbuf-2.0\\2.10.0\\loaders\\pixbufloader_png.dll"`,
		`"loaders\\x.dll"`,
		"",
	}, "\n")
	got := strings.Split(rebaseLoaderCache(root, in), "\n")
	esc := func(p string) string { return `"` + strings.ReplaceAll(p, `\`, `\\`) + `"` }
	want := []string{
		"# GdkPixbuf Image Loader Modules file",
		esc(filepath.Join(root, "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders", "pixbufloader_svg.dll")),
		`"svg" 6 "librsvg" "Scalable Vector Graphics" "LGPL"`,
		esc(filepath.Join(root, "lib", "gdk-pixbuf-2.0", "2.10.0", "loaders", "pixbufloader_png.dll")),
		esc(filepath.Join(root, "loaders", "x.dll")),
		"",
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestBundleRoot(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "ChemAssistentGo.exe")
	if _, ok := bundleRoot(exe); ok {
		t.Fatal("a folder without schemas is no bundle")
	}
	if err := os.MkdirAll(filepath.Join(dir, "share", "glib-2.0", "schemas"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, bundleSchemas), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if root, ok := bundleRoot(exe); !ok || root != dir {
		t.Fatalf("bundleRoot = %q, %v", root, ok)
	}
	if loaderCachePath(dir) != loaderCachePath(dir) || loaderCachePath(dir) == loaderCachePath(dir+"2") {
		t.Fatal("cache path must be stable per folder and differ between folders")
	}
}
