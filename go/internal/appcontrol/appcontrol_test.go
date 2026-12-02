package appcontrol

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
)

// fake is a Controller that starts nothing: systemctl, the process table and the spawn are recorded.
type fake struct {
	*Controller
	ran     [][]string
	out     progs.Output
	runErr  error
	alive   map[int]bool
	killed  []int
	spawned []string
}

func newFake(t *testing.T, goos string) *fake {
	t.Helper()
	f := &fake{alive: map[int]bool{}}
	appDir := filepath.Join(t.TempDir(), "App")
	f.Controller = &Controller{
		OS: goos, PidFile: filepath.Join(t.TempDir(), "app.pid"), Pid: 100,
		Run: func(ctx context.Context, timeout time.Duration, name string, args ...string) (progs.Output, error) {
			f.ran = append(f.ran, append([]string{name}, args...))
			return f.out, f.runErr
		},
		Alive:  func(pid int) bool { return f.alive[pid] },
		Kill:   func(pid int) error { f.killed = append(f.killed, pid); delete(f.alive, pid); return nil },
		Spawn:  func(exe string, args []string) error { f.spawned = append(f.spawned, exe); return nil },
		Exe:    func() (string, error) { return filepath.Join(appDir, ConsoleExe), nil },
		Exists: func(p string) bool { return strings.HasSuffix(p, GUIExe) },
	}
	return f
}

func TestLinuxUsesSystemctlOfTheUser(t *testing.T) {
	f := newFake(t, "linux")
	if !f.IsRunning() {
		t.Fatal("exit 0 = active")
	}
	f.out = progs.Output{Code: 3}
	if f.IsRunning() {
		t.Fatal("exit 3 = not active")
	}
	f.out = progs.Output{}
	if err := f.Start(); err != nil {
		t.Fatal(err)
	}
	if err := f.Stop(); err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"systemctl", "--user", "is-active", "--quiet", Service},
		{"systemctl", "--user", "is-active", "--quiet", Service},
		{"systemctl", "--user", "start", Service},
		{"systemctl", "--user", "stop", Service},
	}
	if !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("%v", f.ran)
	}
	f.out = progs.Output{Code: 5, Stderr: " Unit chem-assistent.service not found.\n"}
	err := f.Start()
	var ce *ControlError
	if !errors.As(err, &ce) || ce.Text != "Unit chem-assistent.service not found." {
		t.Fatalf("%v", err)
	}
	f.out = progs.Output{Code: 1}
	if err := f.Stop(); err == nil || err.Error() != "exit code 1" {
		t.Fatalf("%v", err)
	}
	f.runErr = errors.New(`exec: "systemctl": executable file not found in $PATH`)
	if f.IsRunning() {
		t.Fatal("no systemctl: not running")
	}
	if err := f.Start(); err == nil || !strings.Contains(err.Error(), "systemctl") {
		t.Fatalf("%v", err)
	}
	if len(f.killed) != 0 || len(f.spawned) != 0 {
		t.Fatal("Linux never uses the PID file mode")
	}
}

func TestWindowsPidFile(t *testing.T) {
	f := newFake(t, "windows")
	if f.IsRunning() {
		t.Fatal("no file")
	}
	// Python writes str(pid) in ascii; a Go app writes the same.
	must(t, os.WriteFile(f.PidFile, []byte("4242"), 0o644))
	if f.IsRunning() {
		t.Fatal("a dead (or reused, not our image) process is not the app")
	}
	f.alive[4242] = true
	if !f.IsRunning() {
		t.Fatal("alive")
	}
	if err := f.Start(); err != nil || len(f.spawned) != 0 {
		t.Fatalf("running: nothing to start (%v %v)", err, f.spawned)
	}
	must(t, f.Stop())
	if !reflect.DeepEqual(f.killed, []int{4242}) {
		t.Fatalf("killed %v", f.killed)
	}
	if _, err := os.Stat(f.PidFile); !os.IsNotExist(err) {
		t.Fatal("the PID file stays")
	}
	// The console exe starts its neighbour, the GUI exe.
	must(t, f.Start())
	if len(f.spawned) != 1 || filepath.Base(f.spawned[0]) != GUIExe || filepath.Base(filepath.Dir(f.spawned[0])) != "App" {
		t.Fatalf("%v", f.spawned)
	}
	if len(f.ran) != 0 {
		t.Fatalf("no systemctl on Windows: %v", f.ran)
	}
	// Our own id in the file is not "another running app" (the settings run in their own process).
	must(t, os.WriteFile(f.PidFile, []byte("100"), 0o644))
	f.alive[100] = true
	if f.IsRunning() {
		t.Fatal("own pid")
	}
	// A garbage file.
	must(t, os.WriteFile(f.PidFile, []byte("x"), 0o644))
	if f.IsRunning() {
		t.Fatal("garbage")
	}
	must(t, f.Stop()) // nothing to stop is fine
}

func TestWriteAndRemovePidLikePython(t *testing.T) {
	f := newFake(t, "windows")
	f.Pid = 777
	must(t, f.WritePid())
	raw, _ := os.ReadFile(f.PidFile)
	if string(raw) != "777" { // app_control.write_pid: str(os.getpid()), no newline
		t.Fatalf("%q", raw)
	}
	other := *f.Controller
	other.Pid = 888
	other.RemovePid() // another process's file stays
	if _, err := os.Stat(f.PidFile); err != nil {
		t.Fatal("removed a foreign PID file")
	}
	f.RemovePid()
	if _, err := os.Stat(f.PidFile); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
	if got := strconv.Itoa(777); got != "777" {
		t.Fatal()
	}
}

func TestGUIProgramAndImageNames(t *testing.T) {
	f := newFake(t, "windows")
	dir := t.TempDir()
	gui, console := filepath.Join(dir, GUIExe), filepath.Join(dir, ConsoleExe)
	f.Exe = func() (string, error) { return gui, nil }
	if p, _ := f.GUIProgram(); p != gui {
		t.Fatal(p)
	}
	f.Exists = func(string) bool { return false }
	f.Exe = func() (string, error) { return console, nil }
	if p, _ := f.GUIProgram(); p != console {
		t.Fatal("no neighbour: this program", p)
	}
	for image, want := range map[string]bool{
		`C:\Program Files\ChemAssistent\ChemAssistentGo.exe`: true,
		`C:\x\ChemAssistent.exe`:                             true, // the Python app's bundle
		`C:\x\chem-assistent.exe`:                            true,
		`C:\x\chem-assistent-console.exe`:                    false, // the settings or a self-test, not the app
		`C:\Windows\explorer.exe`:                            false,
		`C:\Python314\pythonw.exe`:                           true, // the Python app from source
		`C:\Python314\python3.14.exe`:                        true,
	} {
		if IsAppImage(image) != want {
			t.Errorf("IsAppImage(%q) != %v", image, want)
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
