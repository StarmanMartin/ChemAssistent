package cliagent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/progs"
)

// FindCommand is the full path of a CLI program ("" if it is not there):
// the command itself if it is a path, else on the PATH or in the usual
// install folders (progs.Find).
func FindCommand(command string) string { return progs.Find(command) }

// ChildEnv is the environment for a CLI: its own folder first on the PATH.
func ChildEnv(program string) []string { return progs.ChildEnv(program) }

// CommandProblem is why the configured CLI cannot start, or "".
func CommandProblem(cfg config.Config) string {
	if !isCLI(cfg.Agent) {
		return ""
	}
	if FindCommand(cfg.AgentCommand) == "" {
		return fmt.Sprintf("%s: “%s” was not found. Install it, or set its full path in the settings.",
			config.AgentLabels[cfg.Agent], cfg.AgentCommand)
	}
	return ""
}

func isCLI(agent string) bool {
	for _, a := range config.CLIAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// CliModels are the models to offer for a CLI agent ("" = its default).
// Codex keeps the models of the logged-in account in
// $CODEX_HOME/models_cache.json (those with visibility "list").
func CliModels(agent string) []string {
	models := append([]string(nil), config.CLIModels[agent]...)
	if len(models) == 0 {
		models = []string{""}
	}
	if agent != "codex" {
		return models
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return models
		}
		home = filepath.Join(user, ".codex")
	}
	raw, err := os.ReadFile(filepath.Join(home, "models_cache.json"))
	if err != nil {
		return models
	}
	var data struct {
		Models []any `json:"models"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return models
	}
	for _, raw := range data.Models {
		item, _ := raw.(map[string]any)
		slug, _ := item["slug"].(string)
		if slug != "" && item["visibility"] == "list" {
			models = append(models, slug)
		}
	}
	return models
}

// CheckCommand runs `<command> --version` for the settings and returns
// "<program>: <first line>".
func CheckCommand(agent, command string) (string, error) {
	program := FindCommand(command)
	if program == "" {
		return "", fmt.Errorf("“%s” was not found. Install %s, or set its full path.", command, config.AgentLabels[agent])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := progs.CommandContext(ctx, program, "--version")
	cmd.Env = ChildEnv(program)
	hideWindow(cmd)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 2 * time.Second // a .cmd shim's node may keep the pipes open after the kill
	err := cmd.Run()
	out := stdout.String() // Python: done.stdout or done.stderr (a warning on stderr is not the version)
	if out == "" {
		out = stderr.String()
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(out, "\r", "")), "\n")
	last := lines[len(lines)-1]
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("Cannot run %s: timed out", program)
		}
		if _, ok := err.(*exec.ExitError); !ok {
			return "", fmt.Errorf("Cannot run %s: %v", program, err)
		}
		if strings.TrimSpace(last) == "" {
			last = fmt.Sprint(cmd.ProcessState.ExitCode())
		}
		return "", fmt.Errorf("%s --version failed: %s", program, last)
	}
	first := strings.TrimSpace(lines[0])
	if first == "" {
		first = "OK"
	}
	return program + ": " + first, nil
}
