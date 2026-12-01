package config

import (
	"fmt"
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
	Env     map[string]string
	URL     string
	Headers map[string]string
	Enabled bool
}

// Entry is the entry as config.json holds it (every key, in config.py's order).
func (s MCPServer) Entry() *Map {
	args := make([]any, len(s.Args))
	for i, a := range s.Args {
		args[i] = a
	}
	return MapOf("name", s.Name, "command", s.Command, "args", args, "env", s.Env,
		"url", s.URL, "headers", s.Headers, "enabled", s.Enabled)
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

func stringMap(v any) map[string]string {
	out := map[string]string{}
	if obj, ok := v.(*Map); ok {
		for _, k := range obj.keys {
			out[k] = pyStr(obj.vals[k])
		}
	}
	return out
}

// NormalizeMCPServer is one valid entry with every key (MCPServerProblem is "").
func NormalizeMCPServer(spec *Map) MCPServer {
	url := strings.TrimSpace(spec.Str("url"))
	s := MCPServer{Name: pyStr(spec.Value("name")), URL: url, Args: []string{}, Env: map[string]string{}, Headers: map[string]string{}}
	if url == "" {
		s.Command = strings.TrimSpace(spec.Str("command"))
		if args, ok := spec.Value("args").([]any); ok {
			for _, a := range args {
				s.Args = append(s.Args, pyStr(a))
			}
		}
		s.Env = stringMap(spec.Value("env"))
	} else {
		s.Headers = stringMap(spec.Value("headers"))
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
