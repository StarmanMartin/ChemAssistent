//go:build linux && cgo

package gnome

import (
	"os"
	"slices"
	"testing"
)

// TestMain forces the in-memory backend before GIO picks its backend (that
// happens at the first GSettings object), so a plain `go test ./...` can never
// write the user's dconf either.
func TestMain(m *testing.M) {
	os.Setenv("GSETTINGS_BACKEND", "memory")
	os.Exit(m.Run())
}

// memoryOnly refuses to run unless GSettings writes go to the in-memory
// backend: the installed Python app owns the real keybinding.
func memoryOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("GSETTINGS_BACKEND") != "memory" {
		t.Fatalf("GSETTINGS_BACKEND is %q, not memory: refusing to touch the real GSettings (use run-private.sh or GSETTINGS_BACKEND=memory)", os.Getenv("GSETTINGS_BACKEND"))
	}
}

func TestRegisterAndUnregister(t *testing.T) {
	memoryOnly(t)
	if _, ok := Read(); !ok {
		t.Skip("GNOME media-keys schemas are not installed")
	}
	if problem, err := register("", ""); problem != "" || err != nil {
		t.Fatal(problem, err)
	}
	if problem, err := Register("<Control>space", "/opt/my app/chem-assistent hotkey"); problem != "" || err != nil {
		t.Fatal(problem, err)
	}
	st, _ := Read()
	if st.Binding != "<Control>space" || st.Command != "/opt/my app/chem-assistent hotkey" || st.Name != BindingName {
		t.Errorf("state %+v", st)
	}
	if !slices.Contains(st.Paths, BindingPath) {
		t.Errorf("path missing: %v", st.Paths)
	}
	// a second registration does not duplicate the path
	Register("<Control><Shift>F5", "x hotkey")
	st, _ = Read()
	n := 0
	for _, p := range st.Paths {
		if p == BindingPath {
			n++
		}
	}
	if n != 1 || st.Binding != "<Control><Shift>F5" {
		t.Errorf("after re-register: %+v", st)
	}
	if problem, err := Unregister(); problem != "" || err != nil {
		t.Fatal(problem, err)
	}
	st, _ = Read()
	if slices.Contains(st.Paths, BindingPath) || st.Binding != "" || st.Command != "" {
		t.Errorf("not removed: %+v", st)
	}
	// removing again is harmless; "" accelerator via Register too
	if _, err := Register("", ""); err != nil {
		t.Fatal(err)
	}
}
