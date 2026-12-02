package settingsform

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/mcp"
)

// MCP servers: the settings edit the list in config.json; parsing and summaries are the MCP client's
// (package mcp), the dialogs' collect() is MCPEdit.Collect, and the Test button starts a server through
// mcp.TestServer (see TestMCPServer).

// ParseMCPServers reads servers from JSON as READMEs give it ({"mcpServers": {...}} of Claude Desktop and
// Cursor, VS Code's {"servers": {...}}, one entry, a list): mcp.ParseServers. The error text is for the user.
func ParseMCPServers(text string) ([]config.MCPServer, error) { return mcp.ParseServers(text) }

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// MCPSummary is the command line or URL of a server for lists (no env/header values): mcp.Summary.
func MCPSummary(s config.MCPServer) string { return mcp.Summary(s) }

// MCPEdit is the MCP dialog's fields as the user typed them.
type MCPEdit struct {
	Name    string
	HTTP    bool
	Enabled bool
	Command string
	Args    string // one per line
	Env     string // NAME=value per line
	URL     string
	Headers string // Name: value per line
}

// MCPEditOf fills the dialog from a server (a zero server = a new one).
func MCPEditOf(s config.MCPServer, isNew bool) MCPEdit {
	e := MCPEdit{Name: s.Name, HTTP: s.URL != "", Enabled: true, Command: s.Command, URL: s.URL}
	if !isNew {
		e.Enabled = s.Enabled
	}
	e.Args = strings.Join(s.Args, "\n")
	var env, headers []string
	for _, kv := range s.EnvPairs() { // the order of config.json: Collect keeps it
		env = append(env, kv.Key+"="+kv.Value)
	}
	for _, kv := range s.HeaderPairs() {
		headers = append(headers, kv.Key+": "+kv.Value)
	}
	e.Env, e.Headers = strings.Join(env, "\n"), strings.Join(headers, "\n")
	return e
}

// Collect is the dialog's collect(): the normalized server, or why the entry is not valid. others are
// the other servers' names (a name may not repeat).
func (e MCPEdit) Collect(others []string) (config.MCPServer, string) {
	spec := config.MapOf("name", strings.TrimSpace(e.Name), "enabled", e.Enabled)
	if e.HTTP {
		spec.Set("url", strings.TrimSpace(e.URL))
		headers := config.NewMap()
		for _, line := range strings.Split(e.Headers, "\n") {
			key, value, colon := strings.Cut(line, ":")
			if strings.TrimSpace(line) != "" && !colon {
				return config.MCPServer{}, fmt.Sprintf("“%s” is no header: write Name: value.", strings.TrimSpace(line))
			}
			if strings.TrimSpace(key) != "" {
				headers.Set(strings.TrimSpace(key), strings.TrimSpace(value))
			}
		}
		spec.Set("headers", headers)
	} else {
		spec.Set("command", strings.TrimSpace(e.Command))
		args := []any{}
		for _, line := range strings.Split(e.Args, "\n") {
			if l := strings.TrimSpace(line); l != "" {
				args = append(args, l)
			}
		}
		spec.Set("args", args)
		env := config.NewMap()
		for _, line := range strings.Split(e.Env, "\n") {
			key, value, eq := strings.Cut(line, "=")
			if strings.TrimSpace(line) != "" && !eq {
				return config.MCPServer{}, fmt.Sprintf("“%s” is no variable: write NAME=value.", strings.TrimSpace(line))
			}
			if strings.TrimSpace(key) != "" {
				env.Set(strings.TrimSpace(key), strings.TrimSpace(value))
			}
		}
		spec.Set("env", env)
	}
	if problem := config.MCPServerProblem(spec); problem != "" {
		return config.MCPServer{}, upperFirst(problem) + "."
	}
	name := spec.Str("name")
	for _, other := range others {
		if other == name {
			return config.MCPServer{}, fmt.Sprintf("There is already a server named %s.", name)
		}
	}
	return config.NormalizeMCPServer(spec), ""
}

// MCPList is the list the dialogs and the page edit, with the names this window knows (loaded, added,
// removed): a server the assistant added meanwhile ("/mcp") is kept on Save (MergeSaved).
type MCPList struct {
	Servers []config.MCPServer
	Known   map[string]bool
}

// NewMCPList starts from the saved servers.
func NewMCPList(servers []config.MCPServer) *MCPList {
	l := &MCPList{Servers: append([]config.MCPServer(nil), servers...), Known: map[string]bool{}}
	for _, s := range servers {
		l.Known[s.Name] = true
	}
	return l
}

// Put adds s, or replaces the server named oldName (or s's name), keeping its place.
func (l *MCPList) Put(s config.MCPServer, oldName string) {
	l.Known[s.Name] = true
	index := -1
	var rest []config.MCPServer
	for _, item := range l.Servers {
		if item.Name == s.Name || (oldName != "" && item.Name == oldName) {
			if index < 0 {
				index = len(rest)
			}
			continue
		}
		rest = append(rest, item)
	}
	if index < 0 {
		index = len(rest)
	}
	l.Servers = append(rest[:index], append([]config.MCPServer{s}, rest[index:]...)...)
}

// Remove drops the server named name.
func (l *MCPList) Remove(name string) {
	var rest []config.MCPServer
	for _, s := range l.Servers {
		if s.Name != name {
			rest = append(rest, s)
		}
	}
	l.Servers = rest
}

// SetEnabled switches a server on or off.
func (l *MCPList) SetEnabled(name string, enabled bool) {
	for i := range l.Servers {
		if l.Servers[i].Name == name {
			l.Servers[i].Enabled = enabled
		}
	}
}

// Names are the servers' names.
func (l *MCPList) Names() []string {
	names := make([]string, 0, len(l.Servers))
	for _, s := range l.Servers {
		names = append(names, s.Name)
	}
	return names
}

// MergeSaved keeps the servers the assistant saved while the window was open (saved is the config as it
// is on disk now); it reports whether the list changed.
func (l *MCPList) MergeSaved(saved []config.MCPServer) bool {
	changed := false
	for _, s := range saved {
		if !l.Known[s.Name] {
			l.Servers = append(l.Servers, s)
			l.Known[s.Name] = true
			changed = true
		}
	}
	return changed
}

// MCPTestTimeout bounds the Test button (a first start with npx or uvx downloads the server).
const MCPTestTimeout = mcp.StartTimeout

// MCPTestStarting is the note while the server starts.
func MCPTestStarting(name string) string {
	return fmt.Sprintf("Starting %s… (a first start with npx or uvx downloads the server)", name)
}

// TestMCPServer is the dialog's Test button: starts the server, lists its tools and ends it again. The
// text is "Works: <info>: n tools (a, b)." or "Did not start: <why>". Call it in a goroutine.
func TestMCPServer(ctx context.Context, spec config.MCPServer) string {
	ctx, cancel := context.WithTimeout(ctx, MCPTestTimeout+10*time.Second)
	defer cancel()
	text, err := mcp.TestServer(ctx, spec, MCPTestTimeout)
	if err != nil {
		return "Did not start: " + err.Error()
	}
	return "Works: " + text
}
