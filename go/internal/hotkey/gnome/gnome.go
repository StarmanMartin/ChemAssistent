// Package gnome registers the hotkey as a GNOME custom keybinding through GIO
// GSettings (hotkey.register_gnome). It is its own package because it needs
// cgo (libgio); on other platforms or without cgo every call reports that
// GNOME shortcuts are unavailable.
package gnome

import (
	"errors"
	"os"
	"testing"
)

import "strings"

const (
	Schema        = "org.gnome.settings-daemon.plugins.media-keys"
	BindingSchema = Schema + ".custom-keybinding"
	// BindingPath is hotkey.GNOME_BINDING_PATH.
	BindingPath = "/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/chem-assistent/"
	// BindingName is the keybinding's visible name.
	BindingName = "ChemAssistent (press twice)"
	// NoGNOME is the problem text when the schemas are missing.
	NoGNOME = "No GNOME keyboard shortcuts on this desktop; the hotkey is off."
)

// State is what GSettings holds about the binding.
type State struct {
	Paths   []string // media-keys custom-keybindings
	Name    string
	Command string
	Binding string
}

// Register makes accelerator (GTK syntax, "<Control>space") a GNOME shortcut
// that runs command (see hotkey.Command); an empty accelerator removes it.
// problem is a message for the log (nothing to do on this desktop), err a real failure.
func Register(accelerator, command string) (problem string, err error) {
	if err := testGuard(); err != nil {
		return "", err
	}
	return register(accelerator, command)
}

// Unregister removes the shortcut (the uninstaller).
func Unregister() (problem string, err error) {
	if err := testGuard(); err != nil {
		return "", err
	}
	return register("", "")
}

// testGuard keeps every test binary off the user's real GNOME settings: whoever calls Register or
// Unregister from a test (the app, the settings, the cmd wiring), it works only with the in-memory
// GSettings backend.
func testGuard() error {
	if testing.Testing() && os.Getenv("GSETTINGS_BACKEND") != "memory" {
		return errors.New("tests may change the GNOME shortcut only with GSETTINGS_BACKEND=memory")
	}
	return nil
}

// Read returns the current state; ok is false without the GNOME schemas.
func Read() (State, bool) { return read() }

func split(joined string) []string {
	if joined == "" {
		return nil
	}
	return strings.Split(joined, "\n")
}
