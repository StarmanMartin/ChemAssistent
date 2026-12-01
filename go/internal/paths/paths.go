// Package paths holds the app's folders and files, the same ones the Python
// app uses (config.py and the modules' *_DIR constants), so both apps share
// their data (owner decision D6).
//
// Every function reads the environment when it is called, so tests redirect
// everything with t.Setenv("XDG_CONFIG_HOME", …) / t.Setenv("XDG_STATE_HOME", …)
// (Windows: APPDATA / LOCALAPPDATA) instead of patching variables.
package paths

import (
	"os"
	"path/filepath"
	"runtime"
)

// AppName is the folder name under the config and state directories.
const AppName = "chem-assistent"

// Windows reports whether the app runs on Windows (config.WINDOWS).
const Windows = runtime.GOOS == "windows"

func home() string {
	if dir, err := os.UserHomeDir(); err == nil {
		return dir
	}
	return "."
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// ConfigDir is config.CONFIG_DIR: %APPDATA%\chem-assistent on Windows,
// $XDG_CONFIG_HOME/chem-assistent (default ~/.config) elsewhere.
func ConfigDir() string {
	if Windows {
		return filepath.Join(envOr("APPDATA", filepath.Join(home(), "AppData", "Roaming")), AppName)
	}
	return filepath.Join(envOr("XDG_CONFIG_HOME", filepath.Join(home(), ".config")), AppName)
}

// StateDir is config.STATE_DIR: %LOCALAPPDATA%\chem-assistent on Windows,
// $XDG_STATE_HOME/chem-assistent (default ~/.local/state) elsewhere.
func StateDir() string {
	if Windows {
		return filepath.Join(envOr("LOCALAPPDATA", filepath.Join(home(), "AppData", "Local")), AppName)
	}
	return filepath.Join(envOr("XDG_STATE_HOME", filepath.Join(home(), ".local", "state")), AppName)
}

// WorkspaceDir is config.WORKSPACE_DIR for the Go app: $CHEMASSISTENT_WORKSPACE
// (as the Python package reads it), else the folder "workspace" next to the
// executable (the installers put it there). Never the working directory.
func WorkspaceDir() string {
	if dir := os.Getenv("CHEMASSISTENT_WORKSPACE"); dir != "" {
		return dir
	}
	exe, err := os.Executable()
	if err != nil {
		return filepath.Join(StateDir(), "workspace") // a folder of the app, not the cwd
	}
	return filepath.Join(filepath.Dir(exe), "workspace")
}

// ConfigFile is config.CONFIG_FILE.
func ConfigFile() string { return filepath.Join(ConfigDir(), "config.json") }

// SocketPath is config.SOCKET_PATH (Linux; AF_UNIX paths are limited to ~100 bytes).
func SocketPath() string {
	return filepath.Join(envOr("XDG_RUNTIME_DIR", StateDir()), AppName+".sock")
}

// EndpointFile is config.ENDPOINT_FILE (Windows: port and token of the app's server).
func EndpointFile() string { return filepath.Join(StateDir(), "endpoint.json") }

// ExchangeDir is config.EXCHANGE_DIR.
func ExchangeDir() string { return filepath.Join(StateDir(), "exchange") }

// HistoryDir is history.HISTORY_DIR.
func HistoryDir() string { return filepath.Join(StateDir(), "history") }

// DownloadsDir is history.DOWNLOADS_DIR.
func DownloadsDir() string { return filepath.Join(StateDir(), "downloads") }

// IssuesDir is issues.ISSUES_DIR.
func IssuesDir() string { return filepath.Join(StateDir(), "issues") }

// JobsFile is jobs.JOBS_FILE.
func JobsFile() string { return filepath.Join(StateDir(), "jobs.json") }

// LessonsFile is lessons.LESSONS_FILE.
func LessonsFile() string { return filepath.Join(StateDir(), "lessons.md") }

// TrainingDir is training.TRAINING_DIR.
func TrainingDir() string { return filepath.Join(StateDir(), "training") }
