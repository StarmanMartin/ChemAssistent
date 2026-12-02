package main

import (
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/StarmanMartin/ChemAssistent/go/internal/appcontrol"
	"github.com/StarmanMartin/ChemAssistent/go/internal/applog"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// startRuntime is app.py main()'s Windows part: the windowed exe has no console and Windows has no
// journal, so the log goes to STATE_DIR/app.log (1 MB, one backup), and the PID file lets the
// settings' Start/Stop app (Python's and Go's) see this process. Linux: nothing (systemd's journal).
// Call the returned function when the program ends (os.Exit skips defers); recoverPanic logs a panic
// where nobody sees stderr.
func startRuntime(goos string) (stop func(), recoverPanic func()) {
	nothing := func() {}
	if goos != "windows" {
		return nothing, nothing
	}
	var logFile *applog.File
	if f, err := applog.Open(filepath.Join(paths.StateDir(), "app.log"), applog.MaxBytes, applog.Backups); err == nil {
		logFile = f
		log.SetOutput(f) // slog's default handler writes through the log package too
	}
	ctl := appcontrol.New()
	if err := ctl.WritePid(); err != nil {
		log.Printf("PID file: %v", err)
	}
	stop = func() {
		ctl.RemovePid()
		if logFile != nil {
			logFile.Close()
		}
	}
	recoverPanic = func() {
		if r := recover(); r != nil {
			log.Printf("ChemAssistent failed: %v\n%s", r, debug.Stack())
			stop()
			os.Exit(1)
		}
	}
	return stop, recoverPanic
}
