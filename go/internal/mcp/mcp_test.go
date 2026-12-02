package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

var _ agent.MCPHub = (*Hub)(nil)

func eq(t *testing.T, got, want any, what string) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Fatalf("%s: got %s, want %s", what, g, w)
	}
}

func contains(t *testing.T, s, part string) {
	t.Helper()
	if !strings.Contains(s, part) {
		t.Fatalf("%q does not contain %q", s, part)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func parseMap(t *testing.T, s string) *config.Map {
	t.Helper()
	m, err := config.ParseMap([]byte(s))
	must(t, err)
	return m
}

func background() context.Context { return context.Background() }

// ---- configuration (test_mcp.py: configuration) --------------------------------

func TestMCPServersInConfigAreValidated(t *testing.T) {
	data := parseMap(t, `{"mcp_servers": [
	  {"name": "files", "command": "npx", "args": ["-y", "pkg", 3], "env": {"KEY": "v"}},
	  {"name": "web", "url": "https://example.com/mcp", "headers": {"Authorization": "Bearer x"}, "enabled": false},
	  {"name": "bad__name", "command": "x"},
	  {"name": "both", "command": "x", "url": "https://x"},
	  {"name": "files", "command": "again"},
	  "not a dict"]}`)
	servers := config.MCPServers(data)
	if len(servers) != 2 || servers[0].Name != "files" || servers[1].Name != "web" {
		t.Fatalf("%+v", servers)
	}
	eq(t, servers[0].Args, []string{"-y", "pkg", "3"}, "args")
	eq(t, servers[0].EnvPairs(), []config.KV{{Key: "KEY", Value: "v"}}, "env")
	if servers[1].Enabled || servers[1].Headers["Authorization"] != "Bearer x" {
		t.Fatalf("%+v", servers[1])
	}
	contains(t, config.MCPServerProblem(parseMap(t, `{"name": "a__b", "command": "x"}`)), "no valid MCP server name")
}

func TestParseServersAcceptsTheUsualJSONShapes(t *testing.T) {
	claude, err := ParseServers(`{"mcpServers": {"filesystem": {"command": "npx", "args": ["-y", "srv", "/data"]}}}`)
	must(t, err)
	if claude[0].Name != "filesystem" {
		t.Fatalf("%+v", claude)
	}
	eq(t, claude[0].Args, []string{"-y", "srv", "/data"}, "args")

	vscode, err := ParseServers(`{"servers": {"Git Hub": {"type": "http", "url": "https://api.example.com/mcp/"}}}`)
	must(t, err)
	eq(t, vscode[0], config.MCPServer{Name: "Git-Hub", URL: "https://api.example.com/mcp/", Args: []string{},
		Env: map[string]string{}, EnvOrder: []string{}, Headers: map[string]string{}, HeaderOrder: []string{}, Enabled: true}, "vscode")

	single, err := ParseServers(`{"name": "x", "command": "uvx", "args": ["mcp-server-time"], "disabled": true}`)
	must(t, err)
	if single[0].Enabled {
		t.Fatal("disabled must disable")
	}

	list, err := ParseServers(`[{"name": "a", "serverUrl": "https://a.test/mcp"}, {"name": "b", "httpUrl": "https://b.test/mcp"}]`)
	must(t, err)
	if list[0].URL != "https://a.test/mcp" || list[1].URL != "https://b.test/mcp" {
		t.Fatalf("%+v", list)
	}
	// env order of the pasted JSON is kept
	ordered, err := ParseServers(`{"name": "o", "command": "x", "env": {"Z": "1", "A": "2"}}`)
	must(t, err)
	eq(t, ordered[0].EnvPairs(), []config.KV{{Key: "Z", Value: "1"}, {Key: "A", Value: "2"}}, "env order")

	for in, want := range map[string]string{
		`{"old": {"type": "sse", "url": "https://x/sse"}}`: "SSE",
		`{nope`:                          "JSON",
		`{"empty": {}}`:                  "either a command or a URL",
		`[]`:                             "No MCP server found",
		`[1]`:                            "must be a JSON object",
		`{"name": "--", "command": "x"}`: "needs a name",
	} {
		if _, err := ParseServers(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", in, err)
		}
	}
	// a long name is cut to 32, double underscores collapse
	long, err := ParseServers(`{"name": "` + strings.Repeat("a", 40) + `__b", "command": "x"}`)
	must(t, err)
	if len(long[0].Name) != 32 {
		t.Fatal(long[0].Name)
	}
	collapsed, err := ParseServers(`{"name": "a__b", "command": "x"}`)
	must(t, err)
	if collapsed[0].Name != "a_b" {
		t.Fatal(collapsed[0].Name)
	}
}

func TestLoadConfigHasTheServers(t *testing.T) {
	private(t)
	must(t, config.SaveRawConfig(parseMap(t, `{"url": "https://eln.example", "user": "u", "password": "p",
	  "mcp_servers": [{"name": "t", "command": "uvx", "args": ["mcp-server-time"]}]}`)))
	c, err := config.LoadConfig(config.Options{})
	must(t, err)
	if c.MCPServers[0].Command != "uvx" {
		t.Fatalf("%+v", c.MCPServers)
	}
}

func TestToolNames(t *testing.T) {
	eq(t, ToolName("files", "read file.v2"), "mcp__files__read_file_v2", "sanitized")
	if n := ToolName(strings.Repeat("s", 32), strings.Repeat("t", 80)); len(n) != 64 {
		t.Fatal(len(n))
	}
	server, tool := SplitToolName("mcp__files__read__deep")
	eq(t, []string{server, tool}, []string{"files", "read__deep"}, "split")
}

func TestSummary(t *testing.T) {
	s, _ := ParseServers(`{"name": "a", "command": "npx", "args": ["-y", "two words", "", "ä"], "env": {"Z": "1", "A": "2"}}`)
	eq(t, Summary(s[0]), `npx -y "two words" "" ä (env: Z, A)`, "command")
	w, _ := ParseServers(`{"name": "w", "url": "https://h.test/mcp", "headers": {"X": "1", "Authorization": "t"}}`)
	eq(t, Summary(w[0]), "https://h.test/mcp (headers: X, Authorization)", "url")
	if got := quoteArg("\u00e4\"\n"); got != `"\u00e4\"\n"` {
		t.Fatal(got)
	}
	if got := quoteArg("\U0001F600 x"); got != `"\ud83d\ude00 x"` {
		t.Fatal(got)
	}
}

// ---- transports ------------------------------------------------------------

func TestStdioServer(t *testing.T) {
	server := NewServer(stdioSpec(t, "fake", nil, "FAKE_MCP_MARK", "from env"))
	must(t, server.Start(background(), 30*time.Second))
	if server.Info != "fake-mcp 1.0" {
		t.Fatal(server.Info)
	}
	var names []string
	for _, tool := range server.Tools {
		names = append(names, tool.Name)
	}
	eq(t, names, []string{"echo", "fail", "slow", "stamp", "pid", "spawn"}, "both pages")
	if !server.Tools[0].ReadOnly || server.Tools[1].ReadOnly {
		t.Fatal("readOnlyHint")
	}

	r, err := server.Call(background(), "echo", map[string]any{"text": "hi"}, 10*time.Second)
	must(t, err)
	eq(t, r, CallResult{OK: true, Text: "echo: hi", Structured: map[string]any{"text": "hi"}}, "echo")
	r, err = server.Call(background(), "stamp", map[string]any{}, 10*time.Second)
	must(t, err)
	eq(t, r.Text, "from env", "env arrives")
	r, err = server.Call(background(), "fail", map[string]any{}, 10*time.Second)
	must(t, err)
	if r.OK || r.Text != "it broke" {
		t.Fatalf("%+v", r)
	}
	_, err = server.Call(background(), "nope", map[string]any{}, 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "no tool") {
		t.Fatal(err)
	}
	server.Close()
	if server.Running() {
		t.Fatal("still running")
	}
	_, err = server.Call(background(), "echo", map[string]any{}, time.Second)
	contains(t, err.Error(), "is not running")
}

func TestStdioServerThatFailsReportsItsStderr(t *testing.T) {
	err := NewServer(stdioSpec(t, "broken", []string{"--fail-start"})).Start(background(), 30*time.Second)
	if err == nil {
		t.Fatal("must fail")
	}
	contains(t, err.Error(), "broken ended with exit code 3")
	contains(t, err.Error(), "missing API key")
}

func TestMissingProgram(t *testing.T) {
	spec := config.NormalizeMCPServer(config.MapOf("name", "x", "command", "/nonexistent/mcp-server"))
	err := NewServer(spec).Start(background(), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Cannot start /nonexistent/mcp-server") {
		t.Fatal(err)
	}
}

func TestProgramThatDoesNotAnswerTimesOut(t *testing.T) {
	if FindCommand("sleep") == "" {
		t.Skip("no sleep")
	}
	spec := config.NormalizeMCPServer(config.MapOf("name", "mute", "command", "sleep", "args", []any{"30"}))
	started := time.Now()
	err := NewServer(spec).Start(background(), 700*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "mute did not answer initialize within") {
		t.Fatal(err)
	}
	if time.Since(started) > 8*time.Second {
		t.Fatalf("took %v", time.Since(started))
	}
}

func TestCancellingACall(t *testing.T) {
	server := NewServer(stdioSpec(t, "fake", nil))
	must(t, server.Start(background(), 30*time.Second))
	defer server.Close()
	ctx, cancel := context.WithCancel(background())
	time.AfterFunc(500*time.Millisecond, cancel)
	started := time.Now()
	_, err := server.Call(ctx, "slow", map[string]any{}, time.Minute)
	if err == nil || !strings.Contains(err.Error(), "Cancelled") {
		t.Fatal(err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatalf("took %v", time.Since(started))
	}
}

func TestCallTimesOut(t *testing.T) {
	server := NewServer(stdioSpec(t, "fake", nil))
	must(t, server.Start(background(), 30*time.Second))
	defer server.Close()
	_, err := server.Call(background(), "slow", map[string]any{}, 400*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "fake did not answer tools/call within") {
		t.Fatal(err)
	}
}

func TestHTTPServer(t *testing.T) {
	for _, sse := range []bool{false, true} {
		t.Run(fmt.Sprintf("sse=%v", sse), func(t *testing.T) {
			fake := newFakeHTTP(t, sse)
			server := NewServer(httpSpec("web", fake.URL(), "Authorization", "Bearer t"))
			must(t, server.Start(background(), 10*time.Second))
			if len(server.Tools) != 6 {
				t.Fatalf("%d tools", len(server.Tools))
			}
			r, err := server.Call(background(), "echo", map[string]any{"text": "over http"}, 10*time.Second)
			must(t, err)
			eq(t, r.Text, "echo: over http", "text")
			later := fake.last().header
			eq(t, later.Get("Mcp-Session-Id"), "session-1", "session id")
			eq(t, later.Get("Authorization"), "Bearer t", "header")
			eq(t, later.Get("Mcp-Protocol-Version"), ProtocolVersion, "protocol version")
			server.Close()
			eq(t, fake.sessionDeleted(), "session-1", "DELETE on close")
		})
	}
}

func TestHTTPErrorsAreExplained(t *testing.T) {
	// 401: the hint about tokens.
	deny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no token given", http.StatusUnauthorized)
	}))
	t.Cleanup(deny.Close)
	err := NewServer(httpSpec("secure", deny.URL+"/mcp")).Start(background(), 5*time.Second)
	if err == nil {
		t.Fatal("must fail")
	}
	contains(t, err.Error(), "secure: HTTP 401 (the server needs authorization: put a token into the server's headers")
	contains(t, err.Error(), "no token")

	// unreachable
	gone := newFakeHTTP(t, false)
	url := gone.URL()
	gone.Server.Close()
	err = NewServer(httpSpec("gone", url)).Start(background(), 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "Cannot reach "+url) {
		t.Fatal(err)
	}
}

func TestTestServer(t *testing.T) {
	text, err := TestServer(background(), stdioSpec(t, "fake", nil), 30*time.Second)
	must(t, err)
	if !strings.HasPrefix(text, "fake-mcp 1.0: 6 tools (echo, fail") {
		t.Fatal(text)
	}
}

// ---- the hub ---------------------------------------------------------------

func newHub(t *testing.T, specs ...config.MCPServer) *Hub {
	t.Helper()
	h := NewHub(specs)
	h.StartTimeout = 30 * time.Second
	t.Cleanup(h.Close)
	return h
}

func TestHubStartsServersOnceAndReportsFailures(t *testing.T) {
	off := stdioSpec(t, "off", nil)
	off.Enabled = false
	h := newHub(t, stdioSpec(t, "fake", nil), stdioSpec(t, "broken", []string{"--fail-start"}), off)
	if !h.Waiting() {
		t.Fatal("must wait")
	}
	problems := h.Start(background())
	if len(problems) != 1 || !strings.HasPrefix(problems[0], "MCP server broken did not start") {
		t.Fatalf("%q", problems)
	}
	if again := h.Start(background()); len(again) != 0 {
		t.Fatalf("reported twice: %q", again)
	}
	if h.Waiting() {
		t.Fatal("still waiting")
	}
	var names []string
	for _, tool := range h.OpenAITools() {
		names = append(names, tool["function"].(map[string]any)["name"].(string))
	}
	eq(t, names, []string{"mcp__fake__echo", "mcp__fake__fail", "mcp__fake__slow", "mcp__fake__stamp", "mcp__fake__pid", "mcp__fake__spawn"}, "names")
	fn := h.OpenAITools()[0]["function"].(map[string]any)
	eq(t, fn["description"], "[MCP server fake] Echo a text back.", "description")
	eq(t, h.OpenAITools()[3]["function"].(map[string]any)["parameters"], map[string]any{"type": "object", "properties": map[string]any{}}, "schema without properties")
	if h.OpenAITools()[0]["type"] != "function" {
		t.Fatal("type")
	}
	if !h.ReadOnly("mcp__fake__echo") || h.ReadOnly("mcp__fake__fail") || h.ReadOnly("mcp__fake__gone") {
		t.Fatal("read only")
	}
	eq(t, h.MCPTools()[0]["annotations"], map[string]any{"readOnlyHint": true}, "mcp annotations")

	out := h.Call(background(), "mcp__fake__echo", `{"text": "x"}`, 10*time.Second)
	if !out.OK || out.Stdout != "echo: x" || string(out.Result) != `{"text":"x"}` || out.Error != "" {
		t.Fatalf("%+v", out)
	}
	out = h.Call(background(), "mcp__fake__fail", "{}", 10*time.Second)
	eq(t, out, Outcome{Error: "it broke"}, "tool error")
	contains(t, h.Call(background(), "mcp__fake__echo", "{x", 10*time.Second).Error, "not valid JSON")
	contains(t, h.Call(background(), "mcp__fake__echo", "[1]", 10*time.Second).Error, "must be a JSON object")
	contains(t, h.Call(background(), "mcp__fake__echo", "null", 10*time.Second).Error, "must be a JSON object")
	contains(t, h.Call(background(), "mcp__fake__gone", "{}", 10*time.Second).Error, "no MCP tool")
	if !h.Has("mcp__fake__echo") || h.Has("mcp__fake__gone") {
		t.Fatal("Has")
	}
}

func TestHubKeepsTheArgumentsAsTheModelWroteThem(t *testing.T) {
	h := newHub(t, stdioSpec(t, "fake", nil))
	h.Start(background())
	out := h.Call(background(), "mcp__fake__echo", `{"text": "ä 12345678901234567890", "extra": 1.50}`, 10*time.Second)
	if !out.OK || out.Stdout != "echo: ä 12345678901234567890" {
		t.Fatalf("%+v", out)
	}
}

func TestHubAddAndRemoveSaveTheSettings(t *testing.T) {
	keyring := private(t)
	must(t, config.SaveRawConfig(parseMap(t, `{"url": "https://eln.example", "user": "u", "password": "secret"}`)))
	h := newHub(t)
	spec := stdioSpec(t, "fake", nil)
	entry := string(mustJSON(t, spec.Entry()))

	out := h.Add(background(), entry)
	if !out.OK {
		t.Fatalf("%+v", out)
	}
	contains(t, out.Stdout, "Added the MCP server fake (fake-mcp 1.0)")
	var listed []map[string]string
	must(t, json.Unmarshal(out.Result, &listed))
	if listed[0]["name"] != "mcp__fake__echo" || listed[0]["description"] != "Echo a text back." {
		t.Fatalf("%v", listed)
	}
	if !h.Has("mcp__fake__echo") {
		t.Fatal("tools are not offered")
	}
	saved := config.ReadRawConfig(config.Options{})
	if list := saved.Value("mcp_servers").([]any); len(list) != 1 || list[0].(*config.Map).Str("name") != "fake" {
		t.Fatalf("%v", saved.Value("mcp_servers"))
	}
	eq(t, saved.Str("password"), "secret", "the rest of the settings is kept")
	_ = keyring
	described := h.Describe()
	contains(t, described, "- fake: ")
	contains(t, described, "running, 6 tools")
	contains(t, described, "(env: FAKE_MCP_SERVER)")

	contains(t, h.Add(background(), entry).Stdout, "Replaced")
	if list := config.ReadRawConfig(config.Options{}).Value("mcp_servers").([]any); len(list) != 1 {
		t.Fatalf("%d entries", len(list))
	}

	broken := string(mustJSON(t, stdioSpec(t, "broken", []string{"--fail-start"}).Entry()))
	out = h.Add(background(), broken)
	if out.OK || !strings.Contains(out.Error, "was not saved") || !strings.Contains(out.Error, "missing API key") {
		t.Fatalf("%+v", out)
	}
	if list := config.ReadRawConfig(config.Options{}).Value("mcp_servers").([]any); len(list) != 1 {
		t.Fatalf("the broken server was saved: %v", list)
	}

	contains(t, h.Add(background(), "{nope").Error, "Not valid JSON")
	contains(t, h.Add(background(), `[{"name": "a", "command": "x"}, {"name": "b", "command": "y"}]`).Error, "exactly one")

	if out := h.Remove(`{"name": "fake"}`); !out.OK || !strings.Contains(out.Stdout, "Removed the MCP server fake") {
		t.Fatalf("%+v", out)
	}
	if h.Has("mcp__fake__echo") {
		t.Fatal("still there")
	}
	if list := config.ReadRawConfig(config.Options{}).Value("mcp_servers").([]any); len(list) != 0 {
		t.Fatalf("%v", list)
	}
	contains(t, h.Remove(`{"name": "fake"}`).Error, "There is no MCP server named fake")
	contains(t, h.Remove(`{}`).Error, "Give the name")
	contains(t, h.Remove(`{x`).Error, "Not valid JSON")
	eq(t, h.Describe(), "No MCP servers are configured.", "nothing configured")
}

func mustJSON(t *testing.T, m *config.Map) []byte {
	t.Helper()
	data, err := config.Encode(m, false)
	must(t, err)
	return data
}

func TestHubDoesNotSaveWhileTheKeyringIsUnreadable(t *testing.T) {
	keyring := private(t)
	must(t, config.SaveRawConfig(parseMap(t, `{"url": "https://eln.example", "user": "u", "password": "secret"}`)))
	config.ResetForTest()
	keyring.SetFail(true)
	h := newHub(t)
	out := h.Add(background(), string(mustJSON(t, stdioSpec(t, "fake", nil).Entry())))
	if out.OK || !strings.Contains(out.Error, "keyring") {
		t.Fatalf("%+v", out)
	}
	if h.Has("mcp__fake__echo") {
		t.Fatal("an unsaved server must not be offered")
	}
	if out := h.Remove(`{"name": "fake"}`); out.OK || !strings.Contains(out.Error, "Could not save the settings") {
		t.Fatalf("%+v", out)
	}
	keyring.SetFail(false)
	eq(t, keyring.Secrets()["password"], "secret", "the password stays in the keyring")
}

func TestHubKeepsTheOtherSavedEntriesAsTheyAre(t *testing.T) {
	private(t)
	must(t, config.SaveRawConfig(parseMap(t, `{"url": "https://eln.example", "user": "u", "password": "p", "mcp_servers": [
	  {"name": "keep", "command": "x", "env": {"Z": "1", "A": "2"}, "future_key": 7}, "junk"]}`)))
	h := newHub(t)
	must2 := h.Add(background(), string(mustJSON(t, stdioSpec(t, "fake", nil).Entry())))
	if !must2.OK {
		t.Fatalf("%+v", must2)
	}
	text, err := os.ReadFile(paths.ConfigFile())
	must(t, err)
	contains(t, string(text), `"future_key": 7`)
	if strings.Index(string(text), `"Z"`) > strings.Index(string(text), `"A"`) {
		t.Fatalf("env order lost:\n%s", text)
	}
	if strings.Contains(string(text), "junk") {
		t.Fatal("entries that are no objects are dropped, as in Python")
	}
}

func TestHubDescribeShowsTheStateOfEachServer(t *testing.T) {
	private(t)
	off := stdioSpec(t, "off", nil)
	off.Enabled = false
	broken := stdioSpec(t, "broken", []string{"--fail-start"})
	web := httpSpec("web", "https://h.test/mcp", "Authorization", "secret-token")
	var list []any
	for _, s := range []config.MCPServer{stdioSpec(t, "fake", nil), off, broken, web} {
		list = append(list, s.Entry())
	}
	cfg := parseMap(t, `{"url": "https://eln.example", "user": "u", "password": "p"}`)
	cfg.Set("mcp_servers", list)
	must(t, config.SaveRawConfig(cfg))

	h := newHub(t, stdioSpec(t, "fake", nil), broken)
	if len(h.Start(background())) != 1 {
		t.Fatal("one problem expected")
	}
	d := h.Describe()
	contains(t, d, "MCP servers in the settings:\n- fake: ")
	contains(t, d, "running, 6 tools: mcp__fake__echo")
	contains(t, d, "- off: ")
	contains(t, d, "disabled in the settings")
	contains(t, d, "failed to start: broken ended with exit code 3")
	contains(t, d, "- web: https://h.test/mcp (headers: Authorization) — not started in this conversation")
	if strings.Contains(d, "secret-token") {
		t.Fatal("header values must not be shown")
	}
}

func TestHubCancelledStartIsTriedAgain(t *testing.T) {
	h := newHub(t, stdioSpec(t, "fake", nil))
	ctx, cancel := context.WithCancel(background())
	cancel()
	if problems := h.Start(ctx); len(problems) != 0 {
		t.Fatalf("%q", problems)
	}
	if !h.Waiting() {
		t.Fatal("a cancelled start must be tried again")
	}
	if len(h.Start(background())) != 0 || h.Waiting() || !h.Has("mcp__fake__echo") {
		t.Fatal("second start")
	}
}

func TestHubClosedStartsNothing(t *testing.T) {
	h := newHub(t, stdioSpec(t, "fake", nil))
	h.Close()
	if len(h.Start(background())) != 0 || h.Has("mcp__fake__echo") {
		t.Fatal("a closed hub started a server")
	}
}

func TestHubOverHTTP(t *testing.T) {
	fake := newFakeHTTP(t, true)
	h := newHub(t, httpSpec("web", fake.URL(), "X-Key", "k"))
	h.Start(background())
	out := h.Call(background(), "mcp__web__echo", `{"text": "sse"}`, 10*time.Second)
	if !out.OK || out.Stdout != "echo: sse" {
		t.Fatalf("%+v", out)
	}
	h.Close()
	eq(t, fake.sessionDeleted(), "session-1", "the session is deleted with the conversation")
}

// ---- processes ---------------------------------------------------------------

func TestCloseEndsAServerThatIgnoresItsInput(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("process groups: unix")
	}
	server := NewServer(stdioSpec(t, "stubborn", []string{"--ignore-stdin"}))
	must(t, server.Start(background(), 30*time.Second))
	pidText, err := server.Call(background(), "pid", map[string]any{}, 10*time.Second)
	must(t, err)
	childText, err := server.Call(background(), "spawn", map[string]any{}, 10*time.Second)
	must(t, err)
	var pid, child int
	fmt.Sscan(pidText.Text, &pid)
	fmt.Sscan(childText.Text, &child)
	// Both must be running before Close; on a loaded CI runner the fresh child may need a moment.
	for deadline := time.Now().Add(2 * time.Second); !(alive(pid) && alive(child)) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	if pid <= 0 || child <= 0 || !alive(pid) || !alive(child) {
		t.Fatalf("pid %d (alive %v) child %d (alive %v)", pid, alive(pid), child, alive(child))
	}
	started := time.Now()
	server.Close()
	if took := time.Since(started); took > 9*time.Second {
		t.Fatalf("Close took %v", took)
	}
	waitGone(t, pid, "the server")
	waitGone(t, child, "its child")
}

func TestCloseOfACooperativeServerIsQuick(t *testing.T) {
	server := NewServer(stdioSpec(t, "fake", nil))
	must(t, server.Start(background(), 30*time.Second))
	started := time.Now()
	server.Close()
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("Close took %v", took)
	}
}

func TestFindCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Unix install dirs (~/.local/bin with shell scripts); Windows lookup is G7's installer work")
	}
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", "")
	if FindCommand("definitely-not-installed") != "" || FindCommand("") != "" || FindCommand("/nonexistent/x") != "" {
		t.Fatal("found something")
	}
	bin := dir + "/.local/bin"
	must(t, os.MkdirAll(bin, 0o755))
	must(t, os.WriteFile(bin+"/mytool", []byte("#!/bin/sh\n"), 0o755))
	if got := FindCommand("mytool"); got != bin+"/mytool" {
		t.Fatalf("%q", got)
	}
	if got := FindCommand("~/.local/bin/mytool"); got != bin+"/mytool" {
		t.Fatalf("%q", got)
	}
	nvm := dir + "/.nvm/versions/node/v20.1.0/bin"
	nvm2 := dir + "/.nvm/versions/node/v22.0.0/bin"
	for _, d := range []string{nvm, nvm2} {
		must(t, os.MkdirAll(d, 0o755))
		must(t, os.WriteFile(d+"/npx", []byte("#!/bin/sh\n"), 0o755))
	}
	if got := FindCommand("npx"); got != nvm2+"/npx" {
		t.Fatalf("newest first: %q", got)
	}
}
