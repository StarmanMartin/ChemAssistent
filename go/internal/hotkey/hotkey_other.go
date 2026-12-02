//go:build !windows

package hotkey

import "errors"

// Listen is Windows only (RegisterHotKey); GNOME uses the keybinding of hotkey/gnome.
func Listen(modifiers, key int, callback func()) (stop func(), err error) {
	return nil, errors.New("RegisterHotKey is Windows only")
}
