package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// Outcome is what a confirmed MCP card answers with (app.Execution.run()'s
// outcome dict): stdout is the tool's text, Result its structuredContent (or
// the tools an add found) as JSON.
type Outcome struct {
	OK     bool
	Stdout string
	Result json.RawMessage
	Error  string
}

// Failure is a failed Outcome with a text.
func Failure(text string) Outcome { return Outcome{Error: text} }

type toolEntry struct {
	server *Server
	tool   Tool
}

// Hub is the MCP servers of one conversation (McpHub). Start starts the
// enabled ones that have not been tried yet (the agent before its first
// request, the bridge for a CLI agent's tools/list); Add/Remove are the
// agent's /mcp tools, after the user confirmed them. It implements the
// agent package's MCPHub.
type Hub struct {
	mu      sync.Mutex
	startMu sync.Mutex
	specs   []config.MCPServer
	servers map[string]*Server
	order   []string // names of the started servers, in start order
	// problems are the start failures, one text per server.
	problems map[string]string
	closed   bool
	tools    map[string]toolEntry
	toolList []string // tools' names in order
	// StartTimeout is START_TIMEOUT_S (tests shorten it).
	StartTimeout time.Duration
}

// NewHub is the hub of the enabled specs (disabled ones are not started).
func NewHub(specs []config.MCPServer) *Hub {
	h := &Hub{servers: map[string]*Server{}, problems: map[string]string{}, tools: map[string]toolEntry{},
		StartTimeout: StartTimeout}
	for _, s := range specs {
		if s.Enabled {
			h.specs = append(h.specs, s)
		}
	}
	return h
}

func (h *Hub) todoLocked() []config.MCPServer {
	var todo []config.MCPServer
	for _, s := range h.specs {
		if h.servers[s.Name] == nil && h.problems[s.Name] == "" {
			todo = append(todo, s)
		}
	}
	return todo
}

// Waiting reports whether Start would still try servers.
func (h *Hub) Waiting() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.todoLocked()) > 0
}

// Start starts the servers not tried yet, in parallel, and returns the
// problems of those that failed ("MCP server x did not start: …"), each
// reported once. A cancelled start is tried again later.
func (h *Hub) Start(ctx context.Context) []string {
	h.startMu.Lock()
	defer h.startMu.Unlock()
	h.mu.Lock()
	todo := h.todoLocked()
	closed := h.closed
	h.mu.Unlock()
	if len(todo) == 0 || closed {
		return nil
	}
	type result struct {
		server *Server
		err    string
	}
	results := make([]result, len(todo))
	var wg sync.WaitGroup
	for i, spec := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil { // a bug must not stop the others
					results[i] = result{err: fmt.Sprint(r)}
				}
			}()
			server := NewServer(spec)
			if err := server.Start(ctx, h.StartTimeout); err != nil {
				if ctx.Err() == nil {
					results[i] = result{err: err.Error()}
				}
				return
			}
			results[i] = result{server: server}
		}()
	}
	wg.Wait()
	var problems []string
	h.mu.Lock()
	for i, spec := range todo {
		r := results[i]
		switch {
		case r.server != nil && h.closed:
			go r.server.Close()
		case r.server != nil:
			h.servers[spec.Name] = r.server
			h.order = append(h.order, spec.Name)
		case r.err != "":
			h.problems[spec.Name] = r.err
			problems = append(problems, fmt.Sprintf("MCP server %s did not start: %s", spec.Name, r.err))
		}
	}
	h.mu.Unlock()
	h.index()
	return problems
}

func (h *Hub) index() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.tools = map[string]toolEntry{}
	h.toolList = nil
	for _, name := range h.order {
		server := h.servers[name]
		if server == nil {
			continue
		}
		for _, tool := range server.Tools {
			full := ToolName(server.Name, tool.Name)
			if _, dup := h.tools[full]; !dup { // setdefault
				h.tools[full] = toolEntry{server, tool}
				h.toolList = append(h.toolList, full)
			}
		}
	}
}

func (h *Hub) entries() []struct {
	name  string
	entry toolEntry
} {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]struct {
		name  string
		entry toolEntry
	}, len(h.toolList))
	for i, name := range h.toolList {
		out[i].name, out[i].entry = name, h.tools[name]
	}
	return out
}

// OpenAITools are the tools for the built-in agent (OpenAI function format).
func (h *Hub) OpenAITools() []map[string]any {
	out := []map[string]any{}
	for _, e := range h.entries() {
		out = append(out, map[string]any{"type": "function", "function": map[string]any{
			"name": e.name, "description": description(e.entry), "parameters": schema(e.entry.tool)}})
	}
	return out
}

// MCPTools are the tools in MCP format (the bridge offers them to a CLI agent).
func (h *Hub) MCPTools() []map[string]any {
	out := []map[string]any{}
	for _, e := range h.entries() {
		out = append(out, map[string]any{"name": e.name, "description": description(e.entry),
			"inputSchema": schema(e.entry.tool), "annotations": map[string]any{"readOnlyHint": e.entry.tool.ReadOnly}})
	}
	return out
}

func description(e toolEntry) string {
	text := strings.TrimSpace(firstNonEmpty(e.tool.Description, e.tool.Title, e.tool.Name))
	return clipRunes("[MCP server "+e.server.Name+"] "+text, MaxDescriptionChars)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// schema is the tool's input schema as an object with properties (some APIs
// refuse an object schema without them; a schema that is no object is replaced).
func schema(tool Tool) map[string]any {
	m := toMap(tool.InputSchema)
	if m == nil || m["type"] != "object" {
		return map[string]any{"type": "object", "properties": map[string]any{}}
	}
	if _, ok := m["properties"].(map[string]any); !ok {
		m["properties"] = map[string]any{}
	}
	return m
}

func toMap(v any) map[string]any {
	switch t := v.(type) {
	case nil:
		return nil
	case map[string]any:
		out := make(map[string]any, len(t)+1)
		for k, e := range t {
			out[k] = e
		}
		return out
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

// Has reports whether name is one of the started tools.
func (h *Hub) Has(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.tools[name]
	return ok
}

// ReadOnly reports whether the server marks the tool read-only (auto-run mode
// "readonly").
func (h *Hub) ReadOnly(name string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tools[name].tool.ReadOnly
}

// Call is one confirmed tool call: arguments is the card's JSON text.
func (h *Hub) Call(ctx context.Context, name, arguments string, timeout time.Duration) Outcome {
	h.mu.Lock()
	entry, ok := h.tools[name]
	h.mu.Unlock()
	if !ok {
		return Failure(fmt.Sprintf("There is no MCP tool %s (any more) in this conversation.", name))
	}
	var decoded any
	dec := json.NewDecoder(strings.NewReader(arguments))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil || dec.More() {
		if err == nil {
			err = fmt.Errorf("extra data after the value")
		}
		return Failure(fmt.Sprintf("The arguments are not valid JSON: %v", err))
	}
	if _, isObject := decoded.(map[string]any); !isObject {
		return Failure("The arguments must be a JSON object.")
	}
	result, err := entry.server.Call(ctx, entry.tool.Name, json.RawMessage(arguments), timeout)
	if err != nil {
		return Failure(err.Error())
	}
	if !result.OK {
		if result.Text == "" {
			return Failure("The tool reported an error.")
		}
		return Failure(result.Text)
	}
	out := Outcome{OK: true, Stdout: result.Text}
	if result.Structured != nil {
		out.Result = marshal(result.Structured)
	}
	return out
}

func marshal(v any) json.RawMessage {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil
	}
	return bytes.TrimSpace(buf.Bytes())
}

// Add is the agent's add_mcp_server, confirmed: text is the entry as JSON. It
// starts the server, and only if that works saves it in the settings and
// offers its tools.
func (h *Hub) Add(ctx context.Context, text string) Outcome {
	specs, err := ParseServers(text)
	if err != nil {
		return Failure(err.Error())
	}
	if len(specs) != 1 {
		return Failure("Give exactly one MCP server.")
	}
	spec := specs[0]
	spec.Enabled = true
	h.Start(ctx) // the others first: Start must not start this one again
	server := NewServer(spec)
	if err := server.Start(ctx, h.StartTimeout); err != nil {
		return Failure(fmt.Sprintf("The MCP server %s did not start, so it was not saved: %v", spec.Name, err))
	}
	replaced, err := SaveServer(spec)
	if err != nil {
		server.Close()
		return Failure(fmt.Sprintf("Could not save the MCP server: %v", err))
	}
	h.mu.Lock()
	old := h.servers[spec.Name]
	if h.closed {
		go server.Close()
	} else {
		h.servers[spec.Name] = server
		if old == nil {
			h.order = append(h.order, spec.Name)
		}
	}
	delete(h.problems, spec.Name)
	kept := h.specs[:0:0]
	for _, s := range h.specs {
		if s.Name != spec.Name {
			kept = append(kept, s)
		}
	}
	h.specs = append(kept, spec)
	h.mu.Unlock()
	if old != nil {
		old.Close()
	}
	h.index()
	type listed struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	var tools []listed
	for _, tool := range server.Tools {
		first, _, _ := strings.Cut(strings.TrimSpace(tool.Description), "\n")
		tools = append(tools, listed{ToolName(spec.Name, tool.Name), clipRunes(first, 200)})
	}
	verb := "Added"
	if replaced {
		verb = "Replaced"
	}
	info := ""
	if server.Info != "" {
		info = " (" + server.Info + ")"
	}
	return Outcome{OK: true, Result: marshal(tools), Stdout: fmt.Sprintf("%s the MCP server %s%s and saved it in the "+
		"settings. It has %d tools; they are available from now on (a CLI agent sees them from the next message on).",
		verb, spec.Name, info, len(tools))}
}

// Remove is the agent's remove_mcp_server, confirmed (text: {"name": …}).
func (h *Hub) Remove(text string) Outcome {
	var data any
	if err := json.Unmarshal([]byte(text), &data); err != nil {
		return Failure(fmt.Sprintf("Not valid JSON: %v", err))
	}
	name := ""
	if m, ok := data.(map[string]any); ok {
		if s, ok := m["name"].(string); ok {
			name = s
		} else if m["name"] != nil && m["name"] != false && m["name"] != "" {
			name = fmt.Sprint(m["name"])
		}
	}
	if name == "" {
		return Failure("Give the name of the MCP server to remove.")
	}
	saved, err := ForgetServer(name)
	if err != nil {
		return Failure(fmt.Sprintf("Could not save the settings: %v", err))
	}
	h.mu.Lock()
	server := h.servers[name]
	delete(h.servers, name)
	delete(h.problems, name)
	var kept []config.MCPServer
	for _, s := range h.specs {
		if s.Name != name {
			kept = append(kept, s)
		}
	}
	h.specs = kept
	var order []string
	for _, n := range h.order {
		if n != name {
			order = append(order, n)
		}
	}
	h.order = order
	h.mu.Unlock()
	if server != nil {
		server.Close()
	}
	h.index()
	if !saved && server == nil {
		return Failure(fmt.Sprintf("There is no MCP server named %s.", name))
	}
	return Outcome{OK: true, Stdout: fmt.Sprintf("Removed the MCP server %s from the settings and from this conversation.", name)}
}

// Describe is the agent's list_mcp_servers: the saved servers and their state here.
func (h *Hub) Describe() string {
	saved := config.MCPServers(config.ReadRawConfig(config.Options{NoSecrets: true}).Map)
	if len(saved) == 0 {
		return "No MCP servers are configured."
	}
	h.mu.Lock()
	servers := make(map[string]*Server, len(h.servers))
	for k, v := range h.servers {
		servers[k] = v
	}
	problems := make(map[string]string, len(h.problems))
	for k, v := range h.problems {
		problems[k] = v
	}
	h.mu.Unlock()
	lines := make([]string, 0, len(saved))
	for _, spec := range saved {
		var state string
		switch {
		case !spec.Enabled:
			state = "disabled in the settings"
		case servers[spec.Name] != nil:
			var names []string
			for _, tool := range servers[spec.Name].Tools {
				names = append(names, ToolName(spec.Name, tool.Name))
			}
			list := strings.Join(names, ", ")
			if list == "" {
				list = "none"
			}
			state = fmt.Sprintf("running, %d tools: %s", len(names), list)
		case problems[spec.Name] != "":
			state = "failed to start: " + clipRunes(problems[spec.Name], 500)
		default:
			state = "not started in this conversation"
		}
		lines = append(lines, fmt.Sprintf("- %s: %s — %s", spec.Name, Summary(spec), state))
	}
	return "MCP servers in the settings:\n" + strings.Join(lines, "\n")
}

// Close ends every server; the hub starts none afterwards.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	servers := make([]*Server, 0, len(h.servers))
	for _, s := range h.servers {
		servers = append(servers, s)
	}
	h.servers = map[string]*Server{}
	h.order = nil
	h.tools = map[string]toolEntry{}
	h.toolList = nil
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func() { defer wg.Done(); s.Close() }()
	}
	wg.Wait()
}
