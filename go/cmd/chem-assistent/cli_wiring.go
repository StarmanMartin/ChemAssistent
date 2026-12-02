package main

import (
	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// installCLIAgents connects the command-line agents (Claude Code, Codex; package cliagent, round 2
// worker A) to the app and the settings. Merge step once cliagent exists:
//
//	deps.NewCLIAgent = func(spec app.CLISpec) (app.Agent, error) { return cliagent.New(...) }
//	deps.CLIModels = cliagent.Models        // cli_models: the CLI's list, Codex's models_cache.json
//	deps.CommandProblem = cliagent.CommandProblem
//	settingsform.CheckCLI = cliagent.CheckCommand
//
// The returned value of cliagent.New must implement app.Agent, and app.BridgeAgent (session token,
// MCPAdmin) and app.SessionAgent (Session, RestoreSession) as cli_agent.CliAgent does. Until then the
// settings say the CLI agents are not available and choosing one gives that problem in the prompt.
func installCLIAgents(deps *app.Deps) {}
