package hotkey

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ipc"
)

func TestDouble(t *testing.T) {
	now := time.Unix(1000, 0)
	d := &Double{Now: func() time.Time { return now }}
	if d.Press() {
		t.Fatal("first press opened")
	}
	now = now.Add(500 * time.Millisecond)
	if !d.Press() {
		t.Fatal("second within the window did not open")
	}
	now = now.Add(100 * time.Millisecond)
	if d.Press() {
		t.Fatal("third press counted as second (state not reset)")
	}
	now = now.Add(700 * time.Millisecond)
	if d.Press() {
		t.Fatal("press after the window opened")
	}
	now = now.Add(DoubleWindow)
	if !d.Press() {
		t.Fatal("exactly at the window must count (<=)")
	}
}

func TestVirtualKey(t *testing.T) {
	cases := map[string]int{"space": 0x20, "Space": 0x20, "a": 'A', "Z": 'Z', "0": '0', "9": '9', "F1": 0x70, "f12": 0x7B}
	for name, want := range cases {
		if got, ok := VirtualKey(name); !ok || got != want {
			t.Errorf("%s: %x %v", name, got, ok)
		}
	}
	for _, name := range []string{"", "F0", "F13", "F01", "ä", "Return", "ab"} {
		if _, ok := VirtualKey(name); ok {
			t.Errorf("%q accepted", name)
		}
	}
}

func TestParseAccelerator(t *testing.T) {
	mods, key, ok := ParseAccelerator("<Control>space")
	if !ok || mods != ModControl || key != "space" {
		t.Errorf("%v %v %v", mods, key, ok)
	}
	mods, key, ok = ParseAccelerator("<Ctrl><Shift><Alt><Super>F5")
	if !ok || mods != ModControl|ModShift|ModAlt|ModWin || key != "F5" {
		t.Errorf("%v %v %v", mods, key, ok)
	}
	for _, bad := range []string{"", "<Control>", "<Control", "<Hyper>a"} {
		if _, _, ok := ParseAccelerator(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestCommand(t *testing.T) {
	if got := Command("/home/u/.local/bin/chem-assistent"); got != "/home/u/.local/bin/chem-assistent hotkey" {
		t.Error(got)
	}
	if got := Command("/home/my user/it's"); got != `'/home/my user/it'"'"'s' hotkey` {
		t.Error(got)
	}
}

type recorder struct{ hotkeys chan struct{} }

func (r recorder) Show()   {}
func (r recorder) Hotkey() { r.hotkeys <- struct{}{} }
func (recorder) Execute(context.Context, string, string, string, string, string) string {
	return ""
}
func (recorder) MCP(context.Context, string, string) any { return nil }

func TestNotifyOverIPC(t *testing.T) {
	dir, _ := os.MkdirTemp("", "hk")
	defer os.RemoveAll(dir)
	cfg := ipc.Config{Socket: filepath.Join(dir, "s.sock")}
	if Notify(cfg) != 1 {
		t.Error("no app: exit code must be 1")
	}
	r := recorder{make(chan struct{}, 1)}
	srv := ipc.NewServer(cfg, r)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if Notify(cfg) != 0 {
		t.Error("exit code 0 expected")
	}
	select {
	case <-r.hotkeys:
	case <-time.After(2 * time.Second):
		t.Fatal("no hotkey request arrived")
	}
}
