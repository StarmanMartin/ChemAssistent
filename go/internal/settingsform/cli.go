package settingsform

import (
	"fmt"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// CheckCLI runs `<command> --version` for the settings' Check button (cli_agent.check_command): the
// program's path and first output line, or an error with the text for the user. The binary sets it
// from package cliagent; nil = this program has no CLI agents.
var CheckCLI func(agent, command string) (string, error)

// CLINotAvailable is the note while CheckCLI is nil.
const CLINotAvailable = "The command-line agents (Claude Code, Codex) are not available in this version yet."

// CLIChecking is the note while the check runs.
func CLIChecking(command string) string { return fmt.Sprintf("Checking %s...", command) }

// CLICommandMissing is the note when the command field is empty.
func CLICommandMissing(agent string) string {
	return fmt.Sprintf("Set the command of %s.", config.AgentLabels[agent])
}

// CheckCommand is _check_worker: the note after checking command of agent. Call it in a goroutine.
func CheckCommand(agent, command string) string {
	if CheckCLI == nil {
		return CLINotAvailable + " " + AgentNotes[agent]
	}
	found, err := CheckCLI(agent, command)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("Found %s. %s", found, AgentNotes[agent])
}
