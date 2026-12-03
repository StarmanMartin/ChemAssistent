package app

import (
	"context"
	"crypto/subtle"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
)

// The app's end of mcp_bridge.py (execute_for_bridge / mcp_for_bridge): a CLI agent's calls arrive over
// ipc and become the same cards as the built-in agent's. Every call carries the session token of its
// conversation (one of the open tabs).

// ClosedText answers a bridge call when its conversation is not open any more.
const ClosedText = "Not run: this ChemAssistent conversation is closed."

// bridgeConversation is the open conversation (any tab) whose CLI agent has this session token
// (_bridge_window).
func (a *App) bridgeConversation(session string) (*Conversation, BridgeAgent) {
	if session == "" {
		return nil, nil
	}
	for _, c := range a.Conversations() {
		if c.IsClosed() {
			continue
		}
		b, ok := c.agent.(BridgeAgent)
		if ok && subtle.ConstantTimeCompare([]byte(b.SessionToken()), []byte(session)) == 1 {
			return c, b
		}
	}
	return nil, nil
}

// ExecuteForBridge is a CLI agent's execute_python or MCP call (from an ipc connection's goroutine): the
// same card as the built-in agent's, if session belongs to the open conversation. ctx ends when the CLI
// is gone (stopped): a card still waiting is then rejected instead of staying for nobody.
func (a *App) ExecuteForBridge(ctx context.Context, session, purpose, code, target, tool string) string {
	c, b := a.bridgeConversation(session)
	if c == nil {
		return ClosedText
	}
	if target == "" {
		target = executor.TargetChemotion
	}
	if target != executor.TargetChemotion && !isMCPTarget(target) {
		return "Not run: unknown target " + target + "."
	}
	if (target == executor.TargetMCPAdd || target == executor.TargetMCPRemove) && !b.MCPAdmin() {
		return "Not run: MCP servers can only be changed in a turn whose message starts with /mcp."
	}
	if strings.TrimFunc(code, pyIsSpace) == "" {
		return "No code given."
	}
	return c.Execute(ctx, purpose, code, target, tool)
}

// MCPForBridge answers the bridge's {"type": "mcp_tools"} (starts the servers) or "mcp_list".
func (a *App) MCPForBridge(ctx context.Context, session, kind string) any {
	c, _ := a.bridgeConversation(session)
	if c == nil || c.hub == nil {
		return map[string]any{"tools": []any{}, "text": "This ChemAssistent conversation is closed."}
	}
	if kind == "mcp_list" {
		return map[string]any{"text": c.hub.Describe()}
	}
	if c.hub.Waiting() && c.isChatBusy() {
		c.setBusy(true, "Starting the MCP servers…")
	}
	for _, problem := range c.hub.Start(ctx) {
		c.onAgentEvent("warning", problem)
	}
	return map[string]any{"tools": c.hub.MCPTools()}
}
