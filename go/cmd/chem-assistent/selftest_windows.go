//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// requireBundleEnv makes a missing bundle an error: the release workflow sets it, a development
// build (started from MSYS2 or the source tree) has no bundle and its self-test skips those checks.
const requireBundleEnv = "CHEMASSISTENT_REQUIRE_BUNDLE"

// platformChecks are the Windows-only checks of the self-test. Order matters: the SVG check loads
// the pixbuf loader DLL, which the module check after it then sees.
func platformChecks() []platformCheck {
	return []platformCheck{
		{"bundle files", plain(checkBundleFiles)},
		{"pixbuf svg loader", plain(checkPixbufSVG)},
		{"loaded modules", plain(checkLoadedModules)},
		// The real Credential Manager only with --real-keyring (CI's throwaway runner): a user's
		// self-test never writes into their keyring.
		{"credential manager", func(real bool) (string, error) {
			if !real {
				return "skipped (only with --real-keyring)", nil
			}
			return "", checkCredentialManager()
		}},
	}
}

// plain adapts a check without the --real-keyring flag.
func plain(check func() error) func(bool) (string, error) {
	return func(bool) (string, error) { return "", check() }
}

func bundleOrSkip() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	root, ok := bundleRoot(exe)
	if !ok {
		if os.Getenv(requireBundleEnv) != "" {
			return "", fmt.Errorf("%s is not a bundle folder (no %s)", filepath.Dir(exe), bundleSchemas)
		}
		return "", nil
	}
	return root, nil
}

// checkBundleFiles: the data GTK, GtkSourceView and the app look up at run time are in the folder.
func checkBundleFiles() error {
	root, err := bundleOrSkip()
	if root == "" {
		return err
	}
	var missing []string
	for _, rel := range []string{
		filepath.Join("lib", "gdk-pixbuf-2.0", "2.10.0", "loaders.cache"),
		filepath.Join("share", "icons", "Adwaita", "index.theme"),
		filepath.Join("share", "icons", "hicolor", "index.theme"),
		filepath.Join("share", "gtksourceview-4", "language-specs", "python3.lang"),
		filepath.Join("skills", "jupyter-calculations", "SKILL.md"),
		"chem-assistent.svg", "chem-assistent-panel.svg", "LICENSE.txt",
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			missing = append(missing, rel)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing in the bundle: %s", strings.Join(missing, ", "))
	}
	return nil
}

// checkPixbufSVG renders the app's own icon through gdk-pixbuf's SVG loader (librsvg): it fails when
// the loader cache points nowhere, a loader DLL or one of its dependencies is missing.
func checkPixbufSVG() error {
	root, err := bundleOrSkip()
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><circle cx="8" cy="8" r="6" fill="#c00"/></svg>`)
	if root != "" {
		if data, rerr := os.ReadFile(filepath.Join(root, "chem-assistent.svg")); rerr == nil {
			svg = data
		}
	} else if err != nil {
		return err
	}
	png, err := gtkx.SVGToPNG(svg, 48)
	if err != nil {
		return err
	}
	if len(png) < 100 || string(png[1:4]) != "PNG" {
		return fmt.Errorf("svg render gave %d bytes that are no PNG", len(png))
	}
	return nil
}

// checkLoadedModules: every DLL the process loaded comes from the bundle folder or from Windows
// itself - none from an MSYS2/mingw install on the PATH (the CI run has none, a user's machine may).
func checkLoadedModules() error {
	root, err := bundleOrSkip()
	if root == "" {
		return err
	}
	rootLower := strings.ToLower(filepath.Clean(root)) + `\`
	sysRoot := strings.ToLower(filepath.Clean(os.Getenv("SystemRoot"))) + `\`
	proc := windows.CurrentProcess()
	var needed uint32
	if err := windows.EnumProcessModules(proc, nil, 0, &needed); err != nil {
		return fmt.Errorf("EnumProcessModules: %w", err)
	}
	mods := make([]windows.Handle, needed/uint32(unsafe.Sizeof(windows.Handle(0)))+16)
	if err := windows.EnumProcessModules(proc, &mods[0], uint32(len(mods))*uint32(unsafe.Sizeof(mods[0])), &needed); err != nil {
		return fmt.Errorf("EnumProcessModules: %w", err)
	}
	count := int(needed) / int(unsafe.Sizeof(mods[0]))
	if count > len(mods) {
		count = len(mods)
	}
	var foreign []string
	for _, m := range mods[:count] {
		buf := make([]uint16, 1024)
		if err := windows.GetModuleFileNameEx(proc, m, &buf[0], uint32(len(buf))); err != nil {
			continue
		}
		path := windows.UTF16ToString(buf)
		low := strings.ToLower(path)
		// \\?\ prefixes and the WinSxS side-by-side store are Windows'.
		low = strings.TrimPrefix(low, `\\?\`)
		if strings.HasPrefix(low, rootLower) || strings.HasPrefix(low, sysRoot) {
			continue
		}
		foreign = append(foreign, path)
	}
	if len(foreign) > 0 {
		return fmt.Errorf("modules from outside the bundle and Windows: %s", strings.Join(foreign, "; "))
	}
	return nil
}

// checkCredentialManager stores, reads and deletes a Unicode secret in the real Credential Manager
// (the key goes away again; the user's own entries are not touched).
func checkCredentialManager() error {
	key := fmt.Sprintf("selftest_%d", os.Getpid())
	value := "p\u00e4ss w\u00f6rd \u2713 " + strings.Repeat("x", 600)
	if err := keystore.Write(key, value, "ChemAssistent self-test"); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	got, err := keystore.Read(key)
	_ = keystore.Delete(key)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if got != value {
		return fmt.Errorf("read back %d characters, wrote %d", len(got), len(value))
	}
	if rest, err := keystore.Read(key); err == nil && rest != "" {
		return fmt.Errorf("the secret is still there after the delete")
	}
	return nil
}
