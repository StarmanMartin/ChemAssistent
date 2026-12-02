package main

import (
	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/cliagent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

// installCLIAgents connects the command-line agents (Claude Code, Codex; package cliagent) to the app
// and the settings: the agent factory, the CLI's model list, the check that the CLI can start, and
// the settings' Check button.
func installCLIAgents(deps *app.Deps) {
	deps.NewCLIAgent = func(spec app.CLISpec) (app.Agent, error) {
		return &cliAgent{cliagent.New(cliagent.Options{
			Config: spec.Config, SystemPrompt: spec.SystemPrompt, OnEvent: spec.OnEvent,
			AutoRun: spec.AutoRun, Address: spec.Address, Token: spec.Token, Workspace: spec.Workspace,
		})}, nil
	}
	deps.CLIModels = cliagent.CliModels
	deps.CommandProblem = cliagent.CommandProblem
	settingsform.CheckCLI = cliagent.CheckCommand
}

// cliAgent adapts *cliagent.CliAgent to the app's interfaces: cliagent's Restore takes the saved
// session id as a third argument (cli_agent.restore(messages, roots, session)); the app calls Restore
// without one (another agent's conversation) or RestoreSession with it (the same CLI's).
type cliAgent struct{ *cliagent.CliAgent }

var (
	_ app.Agent        = (*cliAgent)(nil)
	_ app.BridgeAgent  = (*cliAgent)(nil)
	_ app.SessionAgent = (*cliAgent)(nil)
)

// Restore continues a conversation without a CLI session of this CLI: the CLI gets a transcript.
func (c *cliAgent) Restore(messages []agent.Message, roots []string) {
	c.CliAgent.Restore(messages, roots, "")
}

// RestoreSession continues the same CLI's conversation by its session id.
func (c *cliAgent) RestoreSession(messages []agent.Message, roots []string, session string) {
	c.CliAgent.Restore(messages, roots, session)
}
