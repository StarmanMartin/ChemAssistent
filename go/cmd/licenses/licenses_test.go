package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture: a bundle with one DLL of one package, a data folder, our own exe, and the texts.
func fixture(t *testing.T) Inputs {
	root := t.TempDir()
	in := Inputs{
		Bundle: filepath.Join(root, "bundle"), Input: filepath.Join(root, "input"),
		ModCache: filepath.Join(root, "mod"), GoRoot: filepath.Join(root, "goroot"),
		AppLicense: filepath.Join(root, "LICENSE"), Exes: []string{os.Args[0]},
	}
	exeName := filepath.Base(os.Args[0])
	write(t, filepath.Join(in.Bundle, exeName), "exe")
	write(t, filepath.Join(in.Bundle, "libgtk-3-0.dll"), "dll")
	write(t, filepath.Join(in.Bundle, "share", "icons", "Adwaita", "index.theme"), "x")
	write(t, filepath.Join(in.Bundle, "share", "icons", "Adwaita", "scalable", "a.dll"), "odd but below a data folder")
	write(t, filepath.Join(in.Input, "owners.tsv"), "libgtk-3-0.dll\tmingw-w64-ucrt-x86_64-gtk3\nshare/icons/Adwaita\tmingw-w64-ucrt-x86_64-adwaita-icon-theme\n")
	write(t, filepath.Join(in.Input, "packages.tsv"),
		"mingw-w64-ucrt-x86_64-gtk3\t3.24\tLGPL-2.1-or-later\thttps://gtk.org\n"+
			"mingw-w64-ucrt-x86_64-adwaita-icon-theme\t49\tCC-BY-SA-3.0 OR LGPL-3.0-only\thttps://gnome.org\n")
	write(t, filepath.Join(in.Input, "texts", "mingw-w64-ucrt-x86_64-gtk3", "COPYING"), "LGPL text\r\n")
	write(t, filepath.Join(in.Input, "texts", "mingw-w64-ucrt-x86_64-adwaita-icon-theme", "COPYING"), "LGPL text\n")
	write(t, filepath.Join(in.GoRoot, "LICENSE"), "Go BSD")
	write(t, in.AppLicense, "MIT app")
	return in
}

func TestCollectWritesMarkdown(t *testing.T) {
	in := fixture(t)
	// the test binary's own dependencies (none outside the standard library) need no module cache
	doc, problems := Collect(in)
	if len(problems) > 0 {
		t.Fatalf("problems: %v", problems)
	}
	md := doc.Markdown()
	for _, want := range []string{"gtk3", "adwaita-icon-theme", "Go BSD", "MIT app", "Written offer", SourceContact} {
		if !strings.Contains(md, want) {
			t.Errorf("License.md lacks %q", want)
		}
	}
	// identical texts (CRLF or not) are stored once
	if n := strings.Count(md, "```text\nLGPL text\n```"); n != 1 {
		t.Errorf("LGPL text appears %d times", n)
	}
}

func hasProblem(problems []string, part string) bool {
	for _, p := range problems {
		if strings.Contains(p, part) {
			return true
		}
	}
	return false
}

func TestCollectGaps(t *testing.T) {
	t.Run("unowned dll", func(t *testing.T) {
		in := fixture(t)
		write(t, filepath.Join(in.Bundle, "libnew-1.dll"), "dll")
		if _, p := Collect(in); !hasProblem(p, "libnew-1.dll") {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("missing text", func(t *testing.T) {
		in := fixture(t)
		_ = os.RemoveAll(filepath.Join(in.Input, "texts", "mingw-w64-ucrt-x86_64-gtk3"))
		if _, p := Collect(in); !hasProblem(p, "gtk3") {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("stale owner", func(t *testing.T) {
		in := fixture(t)
		_ = os.Remove(filepath.Join(in.Bundle, "libgtk-3-0.dll"))
		if _, p := Collect(in); !hasProblem(p, "not in the bundle") {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("gpl without exception", func(t *testing.T) {
		in := fixture(t)
		write(t, filepath.Join(in.Input, "packages.tsv"),
			"mingw-w64-ucrt-x86_64-gtk3\t3.24\tGPL-3.0-or-later\thttps://gtk.org\n"+
				"mingw-w64-ucrt-x86_64-adwaita-icon-theme\t49\tLGPL-3.0-only\thttps://gnome.org\n")
		if _, p := Collect(in); !hasProblem(p, "GPL/AGPL") {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("lgpl next to gpl warns only", func(t *testing.T) {
		in := fixture(t)
		write(t, filepath.Join(in.Input, "packages.tsv"),
			"mingw-w64-ucrt-x86_64-gtk3\t3.24\tLGPL-2.1-or-later GPL-3.0-or-later\thttps://gtk.org\n"+
				"mingw-w64-ucrt-x86_64-adwaita-icon-theme\t49\tLGPL-3.0-only\thttps://gnome.org\n")
		doc, p := Collect(in)
		if len(p) > 0 || len(doc.Warnings) != 1 {
			t.Fatalf("problems %v warnings %v", p, doc)
		}
	})
	t.Run("gpl with exception and lgpl pass", func(t *testing.T) {
		in := fixture(t)
		write(t, filepath.Join(in.Input, "packages.tsv"),
			"mingw-w64-ucrt-x86_64-gtk3\t3.24\tGPL-3.0-or-later WITH GCC-exception-3.1\thttps://gtk.org\n"+
				"mingw-w64-ucrt-x86_64-adwaita-icon-theme\t49\tLGPL-3.0-only\thttps://gnome.org\n")
		if _, p := Collect(in); len(p) > 0 {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("no license field", func(t *testing.T) {
		in := fixture(t)
		write(t, filepath.Join(in.Input, "packages.tsv"),
			"mingw-w64-ucrt-x86_64-gtk3\t3.24\t \thttps://gtk.org\n"+
				"mingw-w64-ucrt-x86_64-adwaita-icon-theme\t49\tLGPL-3.0-only\thttps://gnome.org\n")
		if _, p := Collect(in); !hasProblem(p, "no license field") {
			t.Fatalf("problems: %v", p)
		}
	})
	t.Run("missing app license", func(t *testing.T) {
		in := fixture(t)
		_ = os.Remove(in.AppLicense)
		if _, p := Collect(in); !hasProblem(p, "app's license") {
			t.Fatalf("problems: %v", p)
		}
	})
}

func TestEscapeModule(t *testing.T) {
	if got := escapeModule("github.com/Masterminds/semver"); got != "github.com/!masterminds/semver" {
		t.Fatal(got)
	}
}

func TestLicenseFileNames(t *testing.T) {
	for _, n := range []string{"LICENSE", "LICENSE.md", "LICENSE-MIT", "COPYING", "NOTICE", "License.txt", "PATENTS"} {
		if !licenseFile.MatchString(n) {
			t.Errorf("%s should match", n)
		}
	}
	for _, n := range []string{"README.md", "licensing.go", "main.go"} {
		if licenseFile.MatchString(n) {
			t.Errorf("%s should not match", n)
		}
	}
}
