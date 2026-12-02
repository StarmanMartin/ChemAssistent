// Package progs finds the programs the app starts for the user: the CLI
// agents (`claude`, `codex`) and MCP stdio servers (cli_agent.find_command,
// child_env). os/exec is used here only for exec.LookPath; the packages that
// start programs are cliagent and mcp.
package progs

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// SearchDirs are where installers put programs a systemd user service does
// not have on its short PATH (cli_agent.SEARCH_DIRS).
var SearchDirs = []string{
	"~/.local/bin", "~/.claude/local", "~/.npm-global/bin", "~/.bun/bin", "~/.volta/bin",
	"~/.nvm/versions/node/*/bin", "~/.asdf/shims", "/usr/local/bin", "/opt/homebrew/bin",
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

// Find is the full path of a program (cli_agent.find_command): command itself
// if it is a path (only if it is a file), else found on the PATH or in the
// usual install locations (newest node first); "" if not found.
func Find(command string) string {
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
	for _, pattern := range SearchDirs {
		folders, _ := filepath.Glob(expandHome(pattern))
		sort.Sort(sort.Reverse(sort.StringSlice(folders)))
		for _, folder := range folders {
			if found, err := exec.LookPath(filepath.Join(folder, command)); err == nil {
				return found
			}
		}
	}
	return ""
}

// FindOrSelf is Find, or the command itself when unknown (the start then
// fails with the system's message).
func FindOrSelf(command string) string {
	if found := Find(command); found != "" {
		return found
	}
	return command
}

// ChildEnv is the environment for a started program: os.Environ with the
// program's own folder first on the PATH (an npm install under nvm starts
// `node` from there).
func ChildEnv(program string) []string {
	env := os.Environ()
	if !filepath.IsAbs(program) {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), "PATH=") {
			out = append(out, kv)
		}
	}
	return append(out, "PATH="+filepath.Dir(program)+string(os.PathListSeparator)+os.Getenv("PATH"))
}
