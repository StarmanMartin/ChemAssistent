// Package cliagent is cli_agent.py: agents that are command-line programs,
// Claude Code (`claude`) and Codex (`codex`).
//
// A CliAgent has the methods of agent.Agent that the app uses, so the app
// treats both alike. Every user message runs the CLI once, non-interactively,
// with JSON events on stdout (`claude -p --output-format stream-json`,
// `codex exec --json`); later messages resume the CLI's session. The CLIs'
// own tools are switched off; their only tools come from the bridge
// (`chem-assistent mcp-bridge <session file>`, cmd/chem-assistent/bridge.go),
// an MCP server the CLI starts: execute_python reaches the app over ipc and
// waits for the user's confirmation in the result panel (or runs by itself in
// an auto-run mode), plus the read-only file tools and the MCP servers the
// user added.
//
// The CLIs log in with their own accounts; the app neither knows nor needs
// those credentials. os/exec is used here (the CLI, its --version) and in
// mcp (user-configured MCP servers) and progs (exec.LookPath) only.
package cliagent
