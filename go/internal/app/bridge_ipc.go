package app

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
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
	if strings.HasPrefix(tool, tools.ChemotionPrefix) && (target == "" || target == executor.TargetChemotion) {
		return a.chemotionForBridge(ctx, c, tool, code)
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

// chemotionForBridge is a CLI agent's chemotion_<tool> call: the bridge sends the prefixed name as the
// tool and the raw JSON arguments as the code. It becomes the same card as the built-in agent's
// (agent.CallChemotion); a refused render is the answer, nothing runs.
func (a *App) chemotionForBridge(ctx context.Context, c *Conversation, name, raw string) string {
	cat := c.Chemotion()
	if cat == nil {
		return "Not run: the chemotion_ tools are not offered in this conversation."
	}
	return callChemotionJSON(ctx, cat, agent.ExecutorFunc(c.Execute), name, raw)
}

// callChemotionJSON decodes the raw arguments and runs the call through ex.
func callChemotionJSON(ctx context.Context, cat agent.ChemotionTools, ex agent.Executor, name, raw string) string {
	var args map[string]any
	if strings.TrimSpace(raw) == "" {
		raw = "{}"
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil || args == nil {
		return "Error: The arguments must be a JSON object."
	}
	answer, ok := agent.CallChemotion(ctx, cat, ex, name, args, raw)
	if !ok {
		return "There is no tool " + name + " in this conversation."
	}
	return answer
}

// chemotionBridgeTools are the conversation's visible chemotion_ tools as MCP tool objects for the
// bridge (names with the prefix; the CLI adds its own server prefix).
func chemotionBridgeTools(cat agent.ChemotionTools) []map[string]any {
	list := []map[string]any{}
	if cat == nil {
		return list
	}
	for _, t := range cat.Tools() {
		fn, _ := tools.ChemotionTool(t)["function"].(map[string]any)
		list = append(list, map[string]any{"name": fn["name"], "description": fn["description"],
			"inputSchema": fn["parameters"], "annotations": map[string]any{"readOnlyHint": t.Effect == "read"}})
	}
	return list
}

// MCPForBridge answers the bridge's {"type": "mcp_tools"} (starts the servers) or "mcp_list".
func (a *App) MCPForBridge(ctx context.Context, session, kind string) any {
	c, _ := a.bridgeConversation(session)
	if c == nil {
		return map[string]any{"tools": []any{}, "text": "This ChemAssistent conversation is closed."}
	}
	chem := chemotionBridgeTools(c.Chemotion()) // G18: listed with the MCP tools, called as "execute"
	if c.hub == nil {
		if kind == "mcp_list" {
			return map[string]any{"text": "This ChemAssistent conversation is closed."}
		}
		return map[string]any{"tools": []any{}, "chemotion_tools": chem}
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
	return map[string]any{"tools": c.hub.MCPTools(), "chemotion_tools": chem}
}
