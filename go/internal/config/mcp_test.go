package config

import (
	"os"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

func parse(t *testing.T, s string) *Map {
	t.Helper()
	m, err := ParseMap([]byte(s))
	must(t, err)
	return m
}

func TestMCPServerProblems(t *testing.T) {
	stdio := `{"name": "files", "command": "npx", "args": ["-y", "x", 3, true], "env": {"A": "1", "B": 2}}`
	if p := MCPServerProblem(parse(t, stdio)); p != "" {
		t.Fatal(p)
	}
	if p := MCPServerProblem(parse(t, `{"name": "web", "url": "https://h.test/mcp", "headers": {"Authorization": "x"}}`)); p != "" {
		t.Fatal(p)
	}
	for in, want := range map[string]string{
		`{"name": "a__b", "command": "x"}`:                            "no valid MCP server name",
		`{"name": "", "command": "x"}`:                                "no valid MCP server name",
		`{"name": "-x", "command": "x"}`:                              "no valid MCP server name",
		`{"name": "` + strings.Repeat("a", 33) + `", "command": "x"}`: "no valid MCP server name",
		`{"name": "a"}`: "give either a command or a URL",
		`{"name": "a", "command": "x", "url": "http://h"}`:       "give either a command or a URL",
		`{"name": "a", "url": "ftp://h"}`:                        "must start with http://",
		`{"name": "a", "command": "x", "args": "no"}`:            "args must be a list of strings",
		`{"name": "a", "command": "x", "args": [[1]]}`:           "args must be a list of strings",
		`{"name": "a", "command": "x", "env": [1]}`:              "env must be an object of strings",
		`{"name": "a", "url": "http://h", "headers": {"k": {}}}`: "headers must be an object of strings",
	} {
		if p := MCPServerProblem(parse(t, in)); !strings.Contains(p, want) {
			t.Fatalf("%s: %q", in, p)
		}
	}
	if p := MCPServerProblem("not an object"); !strings.Contains(p, "must be a JSON object") {
		t.Fatal(p)
	}
}

func TestMCPServersAreNormalized(t *testing.T) {
	data := parse(t, `{"mcp_servers": [
	  {"name": "files", "command": " npx ", "args": ["-y", 3, true], "env": {"A": 1}, "url": ""},
	  {"name": "files", "command": "again"},
	  {"name": "bad name", "command": "x"},
	  {"name": "web", "url": " https://h.test/mcp ", "command": "", "headers": {"X": "y"}, "enabled": false},
	  {"name": "off0", "command": "c", "enabled": 0},
	  "junk"
	]}`)
	got := MCPServers(data)
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	files := got[0]
	eq(t, files, MCPServer{Name: "files", Command: "npx", Args: []string{"-y", "3", "True"}, Env: map[string]string{"A": "1"},
		EnvOrder: []string{"A"}, Headers: map[string]string{}, HeaderOrder: []string{}, Enabled: true}, "files")
	web := got[1]
	if web.URL != "https://h.test/mcp" || web.Enabled || web.Command != "" || web.Headers["X"] != "y" || len(web.Args) != 0 {
		t.Fatalf("%+v", web)
	}
	if !got[2].Enabled { // only false disables
		t.Fatal("enabled: 0 must stay enabled")
	}
	if MCPServers(MapOf("mcp_servers", "no list")) == nil || len(MCPServers(MapOf())) != 0 {
		t.Fatal("empty lists")
	}
}

func TestMCPServerEntryRoundTrips(t *testing.T) {
	spec := parse(t, `{"name": "files", "command": "npx", "args": ["-y"], "env": {"B": "2", "A": "1"}, "url": "", "headers": {}}`)
	entry := NormalizeMCPServer(spec).Entry()
	eq(t, entry.Keys(), []string{"name", "command", "args", "env", "url", "headers", "enabled"}, "entry keys")
	out, err := Encode(entry, false)
	must(t, err)
	if string(out) != `{"name": "files", "command": "npx", "args": ["-y"], "env": {"B": "2", "A": "1"}, "url": "", "headers": {}, "enabled": true}` {
		t.Fatalf("%s", out)
	}
	back := parse(t, string(out))
	if MCPServerProblem(back) != "" {
		t.Fatal("entry is not valid")
	}
}

func TestMCPEnvAndHeaderOrderSurvivesASave(t *testing.T) {
	setup(t)
	cfg := parse(t, `{"url": "https://eln.test", "user": "u", "password": "p", "mcp_servers": [
	  {"name": "a", "command": "x", "env": {"ZED": "1", "ALPHA": "2", "MID": "3"}},
	  {"name": "w", "url": "https://h.test/mcp", "headers": {"X-Two": "2", "Authorization": "t", "A-One": "1"}}]}`)
	must(t, SaveRawConfig(cfg))

	data := raw()
	servers := MCPServers(data.Map)
	eq(t, servers[0].EnvPairs(), []KV{{"ZED", "1"}, {"ALPHA", "2"}, {"MID", "3"}}, "env pairs")
	eq(t, servers[1].HeaderPairs(), []KV{{"X-Two", "2"}, {"Authorization", "t"}, {"A-One", "1"}}, "header pairs")

	// read -> Entry -> save -> read: the order stays.
	var entries []any
	for _, s := range servers {
		entries = append(entries, s.Entry())
	}
	data.Set("mcp_servers", entries)
	must(t, SaveRawConfig(data.Map))
	text, err := os.ReadFile(paths.ConfigFile())
	must(t, err)
	i := func(key string) int { return strings.Index(string(text), `"`+key+`"`) }
	if !(i("ZED") < i("ALPHA") && i("ALPHA") < i("MID") && i("X-Two") < i("Authorization") && i("Authorization") < i("A-One")) {
		t.Fatalf("order lost in the file:\n%s", text)
	}
	eq(t, load(t).MCPServers[1].HeaderPairs(), []KV{{"X-Two", "2"}, {"Authorization", "t"}, {"A-One", "1"}}, "after load")
}

func TestMCPPairsWithoutAnOrderAreSorted(t *testing.T) {
	s := MCPServer{Name: "a", Command: "x", Env: map[string]string{"B": "2", "A": "1", "C": "3"}, EnvOrder: []string{"C", "gone"}}
	eq(t, s.EnvPairs(), []KV{{"C", "3"}, {"A", "1"}, {"B", "2"}}, "partial order")
}
