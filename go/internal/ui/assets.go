package ui

import (
	"embed"

	"github.com/gotk3/gotk3/gdk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// The app's icons: chem-assistent.svg (dark ring: desktop, window icon) and chem-assistent-panel.svg
// (light ring: top bar and the dark prompt/header). Keep them equal to the ones in the repository root.
//
//go:embed assets/*.svg
var assets embed.FS

// PanelIconPNG and AppIconPNG render the embedded icons (also for the tray later).
func PanelIconPNG(size int) ([]byte, error) { return iconPNG("assets/chem-assistent-panel.svg", size) }

// AppIconPNG is the window icon.
func AppIconPNG(size int) ([]byte, error) { return iconPNG("assets/chem-assistent.svg", size) }

func iconPNG(name string, size int) ([]byte, error) {
	svg, err := assets.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return gtkx.SVGToPNG(svg, size)
}

func pixbufFromPNG(png []byte) *gdk.Pixbuf {
	loader, err := gdk.PixbufLoaderNew()
	if err != nil {
		return nil
	}
	if _, err := loader.Write(png); err != nil {
		return nil
	}
	if err := loader.Close(); err != nil {
		return nil
	}
	pb, err := loader.GetPixbuf()
	if err != nil {
		return nil
	}
	return pb
}

// PanelIconSVG is chem-assistent-panel.svg (the tray icon's file) and AppIconSVG chem-assistent.svg
// (notifications, the desktop entries).
func PanelIconSVG() []byte { return mustAsset("assets/chem-assistent-panel.svg") }

// AppIconSVG is the dark-ring icon.
func AppIconSVG() []byte { return mustAsset("assets/chem-assistent.svg") }

func mustAsset(name string) []byte {
	data, err := assets.ReadFile(name)
	if err != nil {
		return nil
	}
	return data
}
