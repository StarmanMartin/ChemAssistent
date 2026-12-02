package main

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStartRuntimeWindowsWritesLogAndPidFile(t *testing.T) {
	state := t.TempDir()
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("HOME", state)
	defer log.SetOutput(os.Stderr)

	if stop, _ := startRuntime("linux"); stop == nil {
		t.Fatal("no stop function")
	}
	if entries, _ := os.ReadDir(state); len(entries) != 0 {
		t.Fatalf("Linux writes nothing: %v", entries)
	}

	stop, _ := startRuntime("windows")
	log.Printf("hello from the test")
	var pidFile, logFile string
	filepath.WalkDir(state, func(p string, d os.DirEntry, err error) error {
		switch d.Name() {
		case "app.pid":
			pidFile = p
		case "app.log":
			logFile = p
		}
		return nil
	})
	if pidFile == "" || logFile == "" {
		t.Fatalf("pid %q log %q", pidFile, logFile)
	}
	if raw, _ := os.ReadFile(pidFile); string(raw) != strconv.Itoa(os.Getpid()) {
		t.Fatalf("pid file %q", raw)
	}
	if raw, _ := os.ReadFile(logFile); !strings.Contains(string(raw), "hello from the test") {
		t.Fatalf("log %q", raw)
	}
	stop()
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatal("PID file stays")
	}
}
