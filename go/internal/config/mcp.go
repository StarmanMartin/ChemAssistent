package config

import (
	"fmt"
	"sort"
	"strings"
)

// MCP servers (config key mcp_servers, a list): {"name", "command", "args",
// "env"} for a program speaking MCP on stdio, or {"name", "url", "headers"}
// for a Streamable HTTP server; "enabled" false keeps one without starting it.
// Their tools are named mcp__<name>__<tool>, so a name has no "__".

// MCPServer is one normalized entry.
type MCPServer struct {
	Name    string
	Command string
	Args    []string
	// Env and Headers are the values; EnvOrder/HeaderOrder the order of their
	// keys as config.json (or the JSON pasted by the user) has them, which a
	// read-modify-write must keep (Python's dicts do). A key missing from the
	// order list (a caller that builds the maps by hand) follows, sorted.
	Env         map[string]string
	EnvOrder    []string
	URL         string
	Headers     map[string]string
	HeaderOrder []string
	Enabled     bool
}

// KV is one key with its value.
type KV struct{ Key, Value string }

// EnvPairs are the environment variables in order.
func (s MCPServer) EnvPairs() []KV { return orderedPairs(s.Env, s.EnvOrder) }

// HeaderPairs are the HTTP headers in order.
func (s MCPServer) HeaderPairs() []KV { return orderedPairs(s.Headers, s.HeaderOrder) }

func orderedPairs(values map[string]string, order []string) []KV {
	out := make([]KV, 0, len(values))
	seen := map[string]bool{}
	for _, k := range order {
		if v, ok := values[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, KV{k, v})
		}
	}
	var rest []string
	for k := range values {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		out = append(out, KV{k, values[k]})
	}
	return out
}

func pairsMap(pairs []KV) *Map {
	m := NewMap()
	for _, p := range pairs {
		m.Set(p.Key, p.Value)
	}
	return m
}

// Entry is the entry as config.json holds it (every key, in config.py's order).
func (s MCPServer) Entry() *Map {
	args := make([]any, len(s.Args))
	for i, a := range s.Args {
		args[i] = a
	}
	return MapOf("name", s.Name, "command", s.Command, "args", args, "env", pairsMap(s.EnvPairs()),
		"url", s.URL, "headers", pairsMap(s.HeaderPairs()), "enabled", s.Enabled)
}

// MCPServerProblem is why one entry of mcp_servers cannot be used, or "".
func MCPServerProblem(spec any) string {
	m, ok := spec.(*Map)
	if !ok {
		return "an MCP server must be a JSON object"
	}
	name := m.Str("name")
	if !MCPNamePattern.MatchString(name) || strings.Contains(name, "__") {
		return fmt.Sprintf("“%s” is no valid MCP server name (letters, digits, - and _, at most 32 characters, no double underscore)", name)
	}
	command, url := strings.TrimSpace(m.Str("command")), strings.TrimSpace(m.Str("url"))
	if (command != "") == (url != "") {
		return fmt.Sprintf("MCP server %s: give either a command or a URL", name)
	}
	if url != "" && !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return fmt.Sprintf("MCP server %s: the URL must start with http:// or https://", name)
	}
	if m.Truthy("args") {
		args, ok := m.Value("args").([]any)
		if !ok {
			return fmt.Sprintf("MCP server %s: args must be a list of strings", name)
		}
		for _, a := range args {
			if !isScalarNumberOrString(a) {
				return fmt.Sprintf("MCP server %s: args must be a list of strings", name)
			}
		}
	}
	for _, key := range []string{"env", "headers"} {
		if !m.Truthy(key) {
			continue
		}
		obj, ok := m.Value(key).(*Map)
		if !ok {
			return fmt.Sprintf("MCP server %s: %s must be an object of strings", name, key)
		}
		for _, k := range obj.keys {
			if !isScalarNumberOrString(obj.vals[k]) {
				return fmt.Sprintf("MCP server %s: %s must be an object of strings", name, key)
			}
		}
	}
	return ""
}

func stringMap(v any) (map[string]string, []string) {
	out := map[string]string{}
	order := []string{}
	if obj, ok := v.(*Map); ok {
		for _, k := range obj.keys {
			out[k] = pyStr(obj.vals[k])
			order = append(order, k)
		}
	}
	return out, order
}

// NormalizeMCPServer is one valid entry with every key (MCPServerProblem is "").
func NormalizeMCPServer(spec *Map) MCPServer {
	url := strings.TrimSpace(spec.Str("url"))
	s := MCPServer{Name: pyStr(spec.Value("name")), URL: url, Args: []string{}, Env: map[string]string{}, EnvOrder: []string{},
		Headers: map[string]string{}, HeaderOrder: []string{}}
	if url == "" {
		s.Command = strings.TrimSpace(spec.Str("command"))
		if args, ok := spec.Value("args").([]any); ok {
			for _, a := range args {
				s.Args = append(s.Args, pyStr(a))
			}
		}
		s.Env, s.EnvOrder = stringMap(spec.Value("env"))
	} else {
		s.Headers, s.HeaderOrder = stringMap(spec.Value("headers"))
	}
	enabled, set := spec.Get("enabled")
	s.Enabled = !(set && enabled == false) // only false disables
	return s
}

// MCPServers are the valid MCP servers of a raw config, normalized; invalid
// entries (edited by hand) and repeated names are left out.
func MCPServers(data *Map) []MCPServer {
	servers := []MCPServer{}
	names := map[string]bool{}
	entries, _ := data.Value("mcp_servers").([]any)
	for _, spec := range entries {
		if MCPServerProblem(spec) != "" {
			continue
		}
		m := spec.(*Map)
		name := pyStr(m.Value("name"))
		if names[name] {
			continue
		}
		names[name] = true
		servers = append(servers, NormalizeMCPServer(m))
	}
	return servers
}
