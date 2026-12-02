package gnome

import (
	"os"
	"testing"
)

// Register refuses in a test binary without the memory backend (TestMain sets it for the others).
func TestRegisterRefusesTheRealSettingsInTests(t *testing.T) {
	old := os.Getenv("GSETTINGS_BACKEND")
	os.Setenv("GSETTINGS_BACKEND", "dconf")
	defer os.Setenv("GSETTINGS_BACKEND", old)
	if _, err := Register("<Control>space", "x hotkey"); err == nil {
		t.Fatal("Register reached the real GSettings in a test")
	}
	if _, err := Unregister(); err == nil {
		t.Fatal("Unregister reached the real GSettings in a test")
	}
}
