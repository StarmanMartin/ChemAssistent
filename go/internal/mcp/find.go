package mcp

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// searchDirs are where installers put programs a systemd user service does
// not have on its short PATH (cli_agent.SEARCH_DIRS).
var searchDirs = []string{
	"~/.local/bin", "~/.claude/local", "~/.npm-global/bin", "~/.bun/bin", "~/.volta/bin",
	"~/.nvm/versions/node/*/bin", "/usr/local/bin", "/opt/homebrew/bin",
	"~/AppData/Roaming/npm", "~/AppData/Local/Programs/claude",
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// FindCommand is the full path of a program (cli_agent.find_command): command
// itself if it is a path (only if it is a file), else found on the PATH or in
// the usual install locations; "" if not found.
func FindCommand(command string) string {
	command = strings.TrimSpace(command)
	if command == "" {
		return ""
	}
	path := expandHome(command)
	if filepath.Dir(path) != "." {
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path
		}
		return ""
	}
	if found, err := exec.LookPath(command); err == nil {
		return found
	}
	for _, pattern := range searchDirs {
		folders, _ := filepath.Glob(expandHome(pattern))
		sort.Sort(sort.Reverse(sort.StringSlice(folders))) // newest node first
		for _, folder := range folders {
			if found, err := exec.LookPath(filepath.Join(folder, command)); err == nil {
				return found
			}
		}
	}
	return ""
}

// findProgram is FindCommand, or the command itself when unknown (the start
// then fails with the system's message).
func findProgram(command string) string {
	if found := FindCommand(command); found != "" {
		return found
	}
	return command
}
