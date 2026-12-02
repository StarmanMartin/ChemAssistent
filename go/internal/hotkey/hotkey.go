// Package hotkey is hotkey.py without GNOME's GSettings (that is the cgo
// sub-package hotkey/gnome): the GTK-free double-press logic, accelerator
// parsing, Windows virtual-key names and the command GNOME runs.
//
// GNOME/Wayland allows no global grabs, so the hotkey is a GNOME custom
// keybinding whose command is "<binary> hotkey"; that command sends
// {"type": "hotkey"} over ipc and the app opens the prompt when two presses
// arrive within DoubleWindow. On Windows the app registers the key itself
// (Listen, hotkey_windows.go).
package hotkey

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
)

// DoubleWindow is app.HOTKEY_DOUBLE_S: two presses within it open the prompt.
const DoubleWindow = 600 * time.Millisecond

// Subcommand is the argument the binary is started with by GNOME ("hotkey").
const Subcommand = "hotkey"

// Notify is the hotkey command's work (hotkey.notify): tell the running app.
// It returns the process exit code: 0, or 1 when no app runs.
func Notify(cfg ipc.Config) int {
	if err := cfg.Send(ipc.TypeHotkey); err != nil {
		return 1
	}
	return 0
}

// Double is the double-press logic of ChemistryApp.hotkey_pressed.
type Double struct {
	// Now is time.Now unless a test sets it.
	Now func() time.Time

	mu   sync.Mutex
	last time.Time
}

// Press records one press and says whether it was the second within DoubleWindow.
func (d *Double) Press() bool {
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	t := now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.last.IsZero() && t.Sub(d.last) <= DoubleWindow {
		d.last = time.Time{}
		return true
	}
	d.last = t
	return false
}

// Command is the GNOME keybinding's command: the binary and the subcommand,
// shell-quoted like Python's shlex.join (GNOME runs it through a shell).
func Command(binary string) string {
	return shellQuote(binary) + " " + Subcommand
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// Windows modifier flags (MOD_*).
const (
	ModAlt      = 0x1
	ModControl  = 0x2
	ModShift    = 0x4
	ModWin      = 0x8
	ModNoRepeat = 0x4000
)

// ParseAccelerator splits a GTK accelerator ("<Control>space", "<Ctrl><Shift>F5")
// into Windows modifier flags and the key name; ok is false for an empty or
// malformed one. (Gtk.accelerator_parse without GTK.)
func ParseAccelerator(accel string) (modifiers int, key string, ok bool) {
	accel = strings.TrimSpace(accel)
	for strings.HasPrefix(accel, "<") {
		end := strings.IndexByte(accel, '>')
		if end < 0 {
			return 0, "", false
		}
		switch strings.ToLower(accel[1:end]) {
		case "control", "ctrl", "primary":
			modifiers |= ModControl
		case "shift":
			modifiers |= ModShift
		case "alt", "mod1":
			modifiers |= ModAlt
		case "super", "mod4", "meta":
			modifiers |= ModWin
		default:
			return 0, "", false
		}
		accel = accel[end+1:]
	}
	if accel == "" {
		return 0, "", false
	}
	return modifiers, accel, true
}

// VirtualKey is the Windows virtual-key code of a GTK key name (space, a-z,
// 0-9, F1-F12); 0, false for any other.
func VirtualKey(name string) (int, bool) {
	name = strings.ToLower(name)
	switch {
	case name == "space":
		return 0x20, true
	case len(name) == 1 && (name[0] >= 'a' && name[0] <= 'z' || name[0] >= '0' && name[0] <= '9'):
		return int(strings.ToUpper(name)[0]), true
	case len(name) >= 2 && name[0] == 'f':
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 12 && name[1:] == strconv.Itoa(n) {
			return 0x6F + n, true
		}
	}
	return 0, false
}
