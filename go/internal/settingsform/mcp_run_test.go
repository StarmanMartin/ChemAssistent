package settingsform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// minimalMCP is a Streamable HTTP MCP server with one tool.
func minimalMCP(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(body, &req)
		if len(req.ID) == 0 { // a notification
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "fake-server", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		default:
			result = map[string]any{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTestMCPServerSaysWhetherItStarted(t *testing.T) {
	srv := minimalMCP(t)
	spec := config.MCPServer{Name: "web", URL: srv.URL, Enabled: true}
	if got := TestMCPServer(context.Background(), spec); got != "Works: fake-server 1: 1 tools (echo)." {
		t.Fatalf("got %q", got)
	}
	spec = config.MCPServer{Name: "nope", Command: "/nonexistent/program-for-chem-assistent", Enabled: true}
	if got := TestMCPServer(context.Background(), spec); !strings.HasPrefix(got, "Did not start: Cannot start") {
		t.Fatalf("got %q", got)
	}
	if got := MCPTestStarting("web"); got != "Starting web… (a first start with npx or uvx downloads the server)" {
		t.Fatal(got)
	}
}

func TestMCPEnvAndHeaderOrderSurvivesTheDialogAndParsing(t *testing.T) {
	e := MCPEdit{Name: "files", Enabled: true, Command: "npx", Env: "ZED=1\nALPHA=2\nMID=3"}
	s, problem := e.Collect(nil)
	if problem != "" {
		t.Fatal(problem)
	}
	if got := MCPEditOf(s, false).Env; got != "ZED=1\nALPHA=2\nMID=3" {
		t.Fatalf("env order lost: %q", got)
	}
	h := MCPEdit{Name: "web", Enabled: true, HTTP: true, URL: "https://x/mcp", Headers: "X-Z: 1\nAuthorization: Bearer a"}
	s, problem = h.Collect(nil)
	if problem != "" {
		t.Fatal(problem)
	}
	if got := MCPEditOf(s, false).Headers; got != "X-Z: 1\nAuthorization: Bearer a" {
		t.Fatalf("header order lost: %q", got)
	}
	parsed, err := ParseMCPServers(`{"mcpServers": {"a": {"command": "x", "env": {"Z": "1", "A": "2"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := MCPEditOf(parsed[0], false).Env; got != "Z=1\nA=2" {
		t.Fatalf("pasted order lost: %q", got)
	}
}

func TestCheckCommandTexts(t *testing.T) {
	old := CheckCLI
	t.Cleanup(func() { CheckCLI = old })
	CheckCLI = nil
	if got := CheckCommand("claude", "claude"); !strings.HasPrefix(got, CLINotAvailable) {
		t.Fatal(got)
	}
	CheckCLI = func(agent, command string) (string, error) { return "/usr/bin/" + command + ": 2.1.0", nil }
	if got := CheckCommand("claude", "claude"); got != "Found /usr/bin/claude: 2.1.0. "+AgentNotes["claude"] {
		t.Fatal(got)
	}
	CheckCLI = func(string, string) (string, error) {
		return "", errors.New("“x” was not found. Install Claude Code, or set its full path.")
	}
	if got := CheckCommand("claude", "x"); got != "“x” was not found. Install Claude Code, or set its full path." {
		t.Fatal(got)
	}
	if got := CLICommandMissing("codex"); got != "Set the command of "+config.AgentLabels["codex"]+"." {
		t.Fatal(got)
	}
	if got := CLIChecking("claude"); got != "Checking claude..." {
		t.Fatal(got)
	}
}
