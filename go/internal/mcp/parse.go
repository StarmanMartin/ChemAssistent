package mcp

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

var (
	nameBad   = regexp.MustCompile(`[^A-Za-z0-9_-]+`)
	nameRuns  = regexp.MustCompile(`_{2,}`)
	needQuote = regexp.MustCompile(`[\s"']`)
)

// ParseServers reads servers from JSON as READMEs give it: {"mcpServers":
// {name: {...}}} (Claude Desktop, Cursor), {"servers": {...}} (VS Code),
// {name: {...}}, one {"name", "command"/"url", ...} or a list of those;
// normalized. The error (an *Error) says what is wrong, for the user.
func ParseServers(text string) ([]config.MCPServer, error) {
	parsed, err := config.ParseJSON([]byte(text))
	if err != nil {
		return nil, errorf(fmt.Sprintf("Not valid JSON: %v", err))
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
		return nil, errorf("No MCP server found in the JSON.")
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
		return config.MCPServer{}, errorf("An MCP server must be a JSON object.")
	}
	c := m.Clone()
	name := strings.Trim(nameBad.ReplaceAllString(c.Str("name"), "-"), "-_")
	name = clipRunes(nameRuns.ReplaceAllString(name, "_"), 32)
	c.Set("name", name)
	if name == "" {
		return config.MCPServer{}, errorf("The MCP server needs a name.")
	}
	kind := strings.ToLower(c.Str("type"))
	if kind == "" {
		kind = strings.ToLower(c.Str("transport"))
	}
	if kind == "sse" {
		return config.MCPServer{}, errorf(fmt.Sprintf("MCP server %s: the old SSE transport is not supported; use the "+
			"server's Streamable HTTP URL (often ending in /mcp).", name))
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
		return config.MCPServer{}, errorf(upperFirst(problem) + ".")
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

// Summary is the command line or URL of a server, for lists (no env/header values).
func Summary(s config.MCPServer) string {
	if s.URL != "" {
		return s.URL + keyList(" (headers: ", s.HeaderPairs())
	}
	parts := []string{s.Command}
	for _, a := range s.Args {
		parts = append(parts, quoteArg(a))
	}
	return strings.Join(parts, " ") + keyList(" (env: ", s.EnvPairs())
}

func keyList(prefix string, pairs []config.KV) string {
	if len(pairs) == 0 {
		return ""
	}
	keys := make([]string, len(pairs))
	for i, p := range pairs {
		keys[i] = p.Key
	}
	return prefix + strings.Join(keys, ", ") + ")"
}

// quoteArg is Python's _quote: json.dumps (ASCII-only) for an empty argument or
// one with white space or quotes.
func quoteArg(arg string) string {
	if arg != "" && !needQuote.MatchString(arg) {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range arg {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < 0x20 || (r >= 0x7f && r < 0x10000):
			if r == 0x7f {
				b.WriteRune(r)
			} else {
				fmt.Fprintf(&b, `\u%04x`, r)
			}
		case r >= 0x10000:
			r -= 0x10000
			fmt.Fprintf(&b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
