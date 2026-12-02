package app

import (
	"context"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/mcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Agent is what a Conversation needs from its agent: *agent.Agent (the built-in one) and the
// command-line agents (package cliagent, round 2 worker A) both have these methods; it is the
// interface of cli_agent.CliAgent, which has agent.Agent's.
type Agent interface {
	Messages() []agent.Message
	Model() string
	SetModel(model string)
	SetAutoRun(mode string)
	SetVision(vision *bool)
	Restore(messages []agent.Message, roots []string)
	Attachments() []string
	Send(text string, attachments []string)
	SendMCPAdmin(text string, attachments []string)
	Retry()
	Cancel()
	CurrentCallID() string
	ToolDefinitions() []tools.Tool
}

var _ Agent = (*agent.Agent)(nil)

// BridgeAgent is what a CLI agent adds: the token that ties the bridge's requests to its conversation
// (secrets.compare_digest(agent.session_token, session)) and whether this turn may change MCP servers
// ("/mcp"). The built-in agent has neither, so it never accepts a bridge request.
type BridgeAgent interface {
	SessionToken() string
	MCPAdmin() bool
}

// SessionAgent is a CLI agent's own session id (a saved conversation resumes it only with the same CLI).
type SessionAgent interface {
	// Session is the CLI's session id ("" = none yet), saved with the conversation.
	Session() string
	// RestoreSession is Restore with the saved session id ("" when the conversation was another agent's).
	RestoreSession(messages []agent.Message, roots []string, session string)
}

// CLISpec is what a command-line agent is made from (cli_agent.CliAgent(config, prompt, on_event,
// auto_run=, endpoint=)).
type CLISpec struct {
	Config       config.Config
	SystemPrompt string
	OnEvent      func(kind string, data any)
	AutoRun      string
	// Endpoint is the app's ipc address and token, where the bridge's calls go ("" = no server).
	Address, Token string
	Workspace      string
}

// Hub is the conversation's MCP servers (*mcp.Hub; fakes in tests).
type Hub interface {
	agent.MCPHub
	ReadOnly(name string) bool
	MCPTools() []map[string]any
	Call(ctx context.Context, name, arguments string, timeout time.Duration) mcp.Outcome
	Add(ctx context.Context, entryJSON string) mcp.Outcome
	Remove(nameJSON string) mcp.Outcome
	Close()
}

var _ Hub = (*mcp.Hub)(nil)

// cliModelsFor is the model menu of a CLI agent (cli_models).
func (a *App) cliModelsFor(name string) []string {
	if a.deps.CLIModels != nil {
		return a.deps.CLIModels(name)
	}
	var models []string
	for _, m := range config.CLIModels[name] {
		if m != "" {
			models = append(models, m)
		}
	}
	return models
}
