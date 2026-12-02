// Package appcontrol starts, stops and checks the installed app for the settings' "Start app" /
// "Stop app" button (app_control.py). Linux: the systemd user service chem-assistent.service
// (`systemctl --user`, run through package progs). Windows: there is no service manager, so the
// running app records its process id in PidFile (the same file and format as the Python app: the
// Python settings see a running Go app and the reverse) and the settings start the app's exe and end
// the process by that id. GTK-free; nothing here starts a program of its own: systemctl and the app
// go through progs.
package appcontrol

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
)

// Service is the systemd user unit of the installed app (same name as the Python app's).
const Service = "chem-assistent.service"

// GUIExe and ConsoleExe are the two programs of the Windows bundle (go/build/windows/build.sh).
const (
	GUIExe     = "ChemAssistentGo.exe"
	ConsoleExe = "chem-assistent-console.exe"
)

// AppProcessNames are the image names (lower case) whose process may be the app: the Windows bundles of
// the Go app (GUIExe, or a plain `go build`) and of the Python app (app_control.APP_PROCESS_NAMES; its
// "python" from source is IsAppImage's substring rule).
var AppProcessNames = []string{"chemassistentgo.exe", "chemassistent.exe", "chem-assistent.exe"}

// SystemctlTimeout is how long systemctl may take (app_control: 30 s; a start waits for the unit).
const SystemctlTimeout = 30 * time.Second

// PidFile is STATE_DIR/app.pid.
func PidFile() string { return filepath.Join(paths.StateDir(), "app.pid") }

// Controller does the work; New gives the real one, tests replace the functions (nothing real is
// started then).
type Controller struct {
	// OS is "windows" for the PID-file rules, else systemd.
	OS string
	// PidFile is the file with the app's process id (Windows).
	PidFile string
	// Pid is this process.
	Pid int
	// Run runs systemctl (name "systemctl").
	Run func(ctx context.Context, timeout time.Duration, name string, args ...string) (progs.Output, error)
	// Alive says whether pid is a running app process (Windows).
	Alive func(pid int) bool
	// Kill ends the process (Windows: TerminateProcess).
	Kill func(pid int) error
	// Spawn starts the app detached (Windows).
	Spawn func(exe string, args []string) error
	// Exe is this program's path; GUI is the app's exe next to it.
	Exe func() (string, error)
	// Exists says whether a file exists (the GUI exe next to the console exe).
	Exists func(path string) bool
}

// New is the Controller of the running system.
func New() *Controller {
	return &Controller{
		OS: runtime.GOOS, PidFile: PidFile(), Pid: os.Getpid(),
		Run: progs.Run, Alive: alive, Kill: kill,
		Spawn:  func(exe string, args []string) error { return progs.StartDetached(exe, args, filepath.Dir(exe)) },
		Exe:    os.Executable,
		Exists: func(p string) bool { st, err := os.Stat(p); return err == nil && st.Mode().IsRegular() },
	}
}

// ControlError is a failure to start or stop (the settings show its text).
type ControlError struct{ Text string }

func (e *ControlError) Error() string { return e.Text }

func controlErr(err error) error { return &ControlError{Text: err.Error()} }

// IsAppImage reports whether a process image path is the app (a process id may be reused).
func IsAppImage(image string) bool {
	name := strings.ToLower(filepath.Base(strings.ReplaceAll(image, `\`, "/")))
	for _, known := range AppProcessNames {
		if name == known {
			return true
		}
	}
	// The Python app run from source (python.exe, pythonw.exe, python3.14.exe): app_control.py matches
	// "python" as a substring of the image name.
	return strings.Contains(name, "python")
}

func (c *Controller) windows() bool { return c.OS == "windows" }

// --- Linux: systemd -------------------------------------------------------------------------------

func (c *Controller) systemctl(args ...string) (progs.Output, error) {
	out, err := c.Run(context.Background(), SystemctlTimeout, "systemctl", append([]string{"--user"}, append(args, Service)...)...)
	if err != nil {
		return out, controlErr(err)
	}
	return out, nil
}

func (c *Controller) systemctlChecked(args ...string) error {
	out, err := c.systemctl(args...)
	if err != nil {
		return err
	}
	if out.Code != 0 {
		text := strings.TrimSpace(out.Stderr)
		if text == "" {
			text = fmt.Sprintf("exit code %d", out.Code)
		}
		return &ControlError{Text: text}
	}
	return nil
}

// --- Windows: the PID file ------------------------------------------------------------------------

// recordedPid is the app's process id from the file when that process runs (and is not this one).
func (c *Controller) recordedPid() int {
	raw, err := os.ReadFile(c.PidFile)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 || pid == c.Pid || !c.Alive(pid) {
		return 0
	}
	return pid
}

// WritePid records this process as the running app (the Windows app calls it at start).
func (c *Controller) WritePid() error {
	if err := os.MkdirAll(filepath.Dir(c.PidFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(c.PidFile, []byte(strconv.Itoa(c.Pid)), 0o644)
}

// RemovePid removes the file again, if it is still this process's.
func (c *Controller) RemovePid() {
	raw, err := os.ReadFile(c.PidFile)
	if err == nil && strings.TrimSpace(string(raw)) == strconv.Itoa(c.Pid) {
		_ = os.Remove(c.PidFile)
	}
}

// GUIProgram is the exe that starts the app: the console exe's neighbour GUIExe, else this program.
func (c *Controller) GUIProgram() (string, error) {
	exe, err := c.Exe()
	if err != nil {
		return "", err
	}
	if strings.EqualFold(filepath.Base(strings.ReplaceAll(exe, `\`, "/")), ConsoleExe) {
		sibling := filepath.Join(filepath.Dir(exe), GUIExe)
		if c.Exists(sibling) {
			return sibling, nil
		}
	}
	return exe, nil
}

// --- both -----------------------------------------------------------------------------------------

// IsRunning says whether the installed app runs (systemd: the unit is active; Windows: the recorded
// process).
func (c *Controller) IsRunning() bool {
	if c.windows() {
		return c.recordedPid() != 0
	}
	out, err := c.systemctl("is-active", "--quiet")
	return err == nil && out.Code == 0
}

// Start starts the app (nothing happens when it runs already on Windows).
func (c *Controller) Start() error {
	if !c.windows() {
		return c.systemctlChecked("start")
	}
	if c.IsRunning() {
		return nil
	}
	exe, err := c.GUIProgram()
	if err != nil {
		return controlErr(err)
	}
	if err := c.Spawn(exe, nil); err != nil {
		return controlErr(err)
	}
	return nil
}

// Stop ends the app.
func (c *Controller) Stop() error {
	if !c.windows() {
		return c.systemctlChecked("stop")
	}
	if pid := c.recordedPid(); pid != 0 {
		if err := c.Kill(pid); err != nil {
			return controlErr(err)
		}
	}
	_ = os.Remove(c.PidFile) // a file that cannot be removed does not fail the stop (app_control.py)
	return nil
}
