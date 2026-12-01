package settingsform

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// MCP servers: the settings edit the list in config.json only; starting and testing them is the MCP
// client's job (a later milestone). Ports of mcp_client.parse_servers / server_from_json / summary and of
// the dialogs' collect().

var (
	nameBad   = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	nameRuns  = regexp.MustCompile(`_{2,}`)
	needQuote = regexp.MustCompile(`[\s"']`)
)

// ParseMCPServers reads servers from JSON as READMEs give it: {"mcpServers": {name: {...}}} (Claude
// Desktop, Cursor), {"servers": {...}} (VS Code), {name: {...}}, one {"name", "command"/"url", ...} or a
// list of those. The error text is for the user.
func ParseMCPServers(text string) ([]config.MCPServer, error) {
	parsed, err := config.ParseJSON([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("Not valid JSON: %v", err)
	}
	if m, ok := parsed.(*config.Map); ok {
		for _, key := range []string{"mcpServers", "servers", "mcp_servers", "mcp"} {
			switch m.Value(key).(type) {
			case *config.Map, []any:
				parsed = m.Value(key)
			default:
				continue
			}
			break
		}
	}
	var list []any
	switch t := parsed.(type) {
	case *config.Map:
		single := false
		for _, key := range []string{"command", "url", "serverUrl", "httpUrl"} {
			single = single || t.Has(key)
		}
		if single {
			list = []any{t}
		} else {
			for _, name := range t.Keys() {
				spec := t.Value(name)
				if sm, ok := spec.(*config.Map); ok {
					c := sm.Clone()
					if !c.Truthy("name") {
						c.Set("name", name)
					}
					spec = c
				}
				list = append(list, spec)
			}
		}
	case []any:
		list = t
	}
	if len(list) == 0 {
		return nil, errors.New("No MCP server found in the JSON.")
	}
	var out []config.MCPServer
	for _, spec := range list {
		s, err := serverFromJSON(spec)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func serverFromJSON(spec any) (config.MCPServer, error) {
	m, ok := spec.(*config.Map)
	if !ok {
		return config.MCPServer{}, errors.New("An MCP server must be a JSON object.")
	}
	c := m.Clone()
	name := strings.Trim(nameBad.ReplaceAllString(c.Str("name"), "-"), "-_")
	name = nameRuns.ReplaceAllString(name, "_")
	if r := []rune(name); len(r) > 32 {
		name = string(r[:32])
	}
	c.Set("name", name)
	if name == "" {
		return config.MCPServer{}, errors.New("The MCP server needs a name.")
	}
	kind := strings.ToLower(c.Str("type"))
	if kind == "" {
		kind = strings.ToLower(c.Str("transport"))
	}
	if kind == "sse" {
		return config.MCPServer{}, fmt.Errorf("MCP server %s: the old SSE transport is not supported; use the server's Streamable HTTP URL (often ending in /mcp).", name)
	}
	url := c.Str("url")
	for _, key := range []string{"serverUrl", "httpUrl"} {
		if url == "" {
			url = c.Str(key)
		}
	}
	c.Set("url", url)
	if d, ok := c.Value("disabled").(bool); ok && d {
		c.Set("enabled", false)
	}
	if problem := config.MCPServerProblem(c); problem != "" {
		return config.MCPServer{}, errors.New(upperFirst(problem) + ".")
	}
	return config.NormalizeMCPServer(c), nil
}

func upperFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

// MCPSummary is the command line or URL of a server for lists (no env/header values).
func MCPSummary(s config.MCPServer) string {
	if s.URL != "" {
		keys := sortedKeys(s.Headers)
		if len(keys) > 0 {
			return s.URL + " (headers: " + strings.Join(keys, ", ") + ")"
		}
		return s.URL
	}
	parts := []string{s.Command}
	for _, a := range s.Args {
		if a == "" || needQuote.MatchString(a) {
			b, _ := json.Marshal(a)
			a = string(b)
		}
		parts = append(parts, a)
	}
	text := strings.Join(parts, " ")
	if keys := sortedKeys(s.Env); len(keys) > 0 {
		text += " (env: " + strings.Join(keys, ", ") + ")"
	}
	return text
}

// sortedKeys are the keys sorted (a Go map has no order; Python's dict kept the file's).
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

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
	for _, k := range sortedKeys(s.Env) {
		env = append(env, k+"="+s.Env[k])
	}
	for _, k := range sortedKeys(s.Headers) {
		headers = append(headers, k+": "+s.Headers[k])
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
