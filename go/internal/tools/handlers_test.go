package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
)

// isolate points every config/state folder at temp dirs (no real state in tests).
func isolate(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	t.Setenv("APPDATA", filepath.Join(root, "config"))
	t.Setenv("LOCALAPPDATA", filepath.Join(root, "state"))
}

func decodeArgs(t *testing.T, raw string) map[string]any {
	t.Helper()
	var args map[string]any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil {
		t.Fatal(raw, err)
	}
	return args
}

// --- a minimal loop: Agent._dispatch for these tools, in Python's order -----------------------

type loop struct {
	jupyter, headless, mcp, mcpAdmin, developer bool
	cfg                                         config.Config
	workspace                                   string
	opt                                         issues.Options
	names                                       []string
	failedRun                                   bool
	answers                                     []string
	events                                      []string
	executions                                  []Execution
}

func (l *loop) event(s string) { l.events = append(l.events, s) }

func (l *loop) execute(e Execution) string {
	l.executions = append(l.executions, e)
	answer := l.answers[0]
	l.answers = l.answers[1:]
	return answer
}

func (l *loop) dispatch(name, raw string) string {
	args := decodeArgs(t0, raw)
	if call, answer, ok := ExecuteCall(name, args, l.jupyter); ok {
		if answer != "" {
			return answer
		}
		return RunOutcome(l.execute(call), &l.failedRun, l.headless)
	}
	if l.mcp && strings.HasPrefix(name, MCPToolPrefix) && name == "mcp__fake__echo" {
		return l.execute(MCPToolCall(name, raw, args))
	}
	if l.mcp && l.mcpAdmin && IsMCPAdminTool(name) {
		if name == "list_mcp_servers" {
			l.event(ToolSummary(name, args))
			return "No MCP servers are configured."
		}
		call, _ := MCPAdminCall(name, raw, args)
		return l.execute(call)
	}
	if name == "jupyter_jobs" && l.jupyter {
		return JupyterJobs(args, func() string { return "JOBS TEXT" }, l.event)
	}
	if name == "save_lesson" && !l.headless {
		return SaveLesson(args, l.workspace, l.event)
	}
	if name == "report_api_bug" && l.developer {
		return ReportAPIBug(args, l.cfg, l.opt, l.event)
	}
	return UnknownTool(name, l.names)
}

var t0 *testing.T // the running test, for decodeArgs inside the loop helper

type handlerFixture struct {
	Cases []struct {
		ID      string          `json:"id"`
		Flags   map[string]bool `json:"flags"`
		Answers []string        `json:"answers"`
		Names   []string        `json:"names"`
		Results []struct {
			Name       string     `json:"name"`
			Raw        string     `json:"raw"`
			Answer     string     `json:"answer"`
			Events     [][]string `json:"events"`
			Executions []struct {
				Purpose, Code, Target, Tool string
			} `json:"executions"`
		} `json:"results"`
		LessonsAfter []string `json:"lessons_after"`
	} `json:"cases"`
}

func TestCompatHandlers(t *testing.T) {
	var fx handlerFixture
	loadJSON(t, "handlers.json", &fx)
	t0 = t
	calls := 0
	for _, c := range fx.Cases {
		isolate(t)
		l := &loop{
			jupyter: c.Flags["jupyter"], headless: c.Flags["headless"], mcp: c.Flags["mcp"],
			mcpAdmin: c.Flags["mcp_admin"], developer: c.Flags["developer"],
			cfg:       config.Config{Agent: "api", DeveloperMode: c.Flags["developer"]},
			workspace: filepath.Join(agentDir, "workspace"),
			names:     c.Names, answers: append([]string(nil), c.Answers...),
		}
		for _, r := range c.Results {
			l.events, l.executions = nil, nil
			got := l.dispatch(r.Name, r.Raw)
			calls++
			if got != r.Answer {
				t.Errorf("%s/%s %s:\n got: %q\nwant: %q", c.ID, r.Name, r.Raw, got, r.Answer)
			}
			var events [][]string
			for _, e := range l.events {
				events = append(events, []string{"tool", e})
			}
			if !reflect.DeepEqual(events, r.Events) && !(len(events) == 0 && len(r.Events) == 0) {
				t.Errorf("%s/%s events %v, want %v", c.ID, r.Name, events, r.Events)
			}
			if len(l.executions) != len(r.Executions) {
				t.Errorf("%s/%s: %d executions, want %d", c.ID, r.Name, len(l.executions), len(r.Executions))
				continue
			}
			for i, e := range l.executions {
				w := r.Executions[i]
				if e.Purpose != w.Purpose || e.Code != w.Code || e.Target != w.Target || e.Tool != w.Tool {
					t.Errorf("%s/%s execution:\n got: %+v\nwant: %+v", c.ID, r.Name, e, w)
				}
			}
		}
		if c.ID == "lessons" || c.ID == "lessons-headless" {
			_, entries := lessons.Parse(lessons.ReadText())
			var keys []string
			for _, e := range entries {
				keys = append(keys, e.Key)
			}
			if !reflect.DeepEqual(keys, c.LessonsAfter) && !(len(keys) == 0 && len(c.LessonsAfter) == 0) {
				t.Errorf("%s: lessons %v, want %v", c.ID, keys, c.LessonsAfter)
			}
		}
	}
	t.Logf("%d handler calls compared with Python's _dispatch", calls)
}

// --- ports of tests/test_lessons.py ---------------------------------------------------------

func TestSaveLessonTool(t *testing.T) { // test_save_lesson_tool
	isolate(t)
	var events []string
	event := func(s string) { events = append(events, s) }
	saved := SaveLesson(map[string]any{"key": "collection-path", "topic": "chemotion_api", "text": "Paths start with a slash."}, "", event)
	refused := SaveLesson(map[string]any{"key": "BAD KEY", "topic": "other", "text": "x"}, "", event)
	if !strings.HasPrefix(saved, "Lesson collection-path saved") || !strings.HasPrefix(refused, "Not saved") {
		t.Fatal(saved, refused)
	}
	if !reflect.DeepEqual(events, []string{"Saved a lesson: collection-path"}) { // the refusal is not shown
		t.Fatal(events)
	}
	if _, entries := lessons.Parse(lessons.ReadText()); len(entries) != 1 || entries[0].Key != "collection-path" {
		t.Fatal(entries)
	}
	SaveLesson(map[string]any{"key": "collection-path", "remove": true}, "", event)
	if _, entries := lessons.Parse(lessons.ReadText()); len(entries) != 0 {
		t.Fatal(entries)
	}
	if events[len(events)-1] != "Removed a lesson: collection-path" {
		t.Fatal(events)
	}
}

func TestReminderAfterAFixedFailure(t *testing.T) { // test_reminder_after_a_fixed_failure
	failed := false
	answers := []string{FailedText + "\nAttributeError", RanText, RanText, RanText}
	var got []string
	for _, a := range answers[:3] {
		got = append(got, RunOutcome(a, &failed, false))
	}
	if strings.Contains(got[0], LessonReminder) {
		t.Error("reminder on the failure")
	}
	if !strings.HasSuffix(got[1], LessonReminder) { // the run after the failure
		t.Error(got[1])
	}
	if strings.Contains(got[2], LessonReminder) { // only once
		t.Error(got[2])
	}
	// a new user message resets failedRun: a success alone gets no reminder
	failed = false
	if out := RunOutcome(answers[3], &failed, false); strings.Contains(out, LessonReminder) {
		t.Error(out)
	}
	// headless: no reminder, but the flag is cleared
	failed = false
	RunOutcome(FailedText, &failed, true)
	if out := RunOutcome(RanText, &failed, true); strings.Contains(out, LessonReminder) || failed {
		t.Error(out, failed)
	}
}

// --- ports of tests/test_issues.py (the tool) -------------------------------------------------

type ghServer struct {
	*httptest.Server
	mu      sync.Mutex
	created []map[string]any
}

func newGH(t *testing.T) *ghServer {
	s := &ghServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.URL.Path == "/about":
			w.Write([]byte("<h4>Version: v3.1.2</h4>"))
		case r.URL.Path == "/issues" && r.Method == http.MethodGet:
			w.Write([]byte(`[{"number": 7, "title": "sample.save() drops the solvent", "html_url": "https://github.com/x/7"}]`))
		case r.URL.Path == "/issues" && r.Method == http.MethodPost:
			var data map[string]any
			json.NewDecoder(r.Body).Decode(&data)
			s.created = append(s.created, data)
			w.WriteHeader(201)
			w.Write([]byte(`{"number": 9, "html_url": "https://github.com/x/9"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func TestReportAPIBugTool(t *testing.T) { // test_tool_only_in_developer_mode (the handler half)
	isolate(t)
	gh := newGH(t)
	cfg := config.Config{URL: gh.URL, VerifyTLS: true, Agent: "api", AIURL: "http://ai.example/v1", AIModel: "test-model", DeveloperMode: true}
	opt := issues.Options{Workspace: t.TempDir(), GitHubAPI: gh.URL + "/issues"}
	var events []string
	event := func(s string) { events = append(events, s) }

	text := ReportAPIBug(map[string]any{"title": "Bug", "description": "Broken."}, cfg, opt, event)
	if !strings.Contains(text, "No GitHub token") {
		t.Fatal(text)
	}
	if !reflect.DeepEqual(events, []string{"Reported a chemotion_api bug: Bug"}) {
		t.Fatal(events)
	}
	if len(gh.created) != 0 {
		t.Fatal("created without a token")
	}

	cfg.GithubToken = "ghp_test"
	text = ReportAPIBug(map[string]any{"title": "Reaction.save() loses the yield", "description": "Steps ..."}, cfg, opt, event)
	if !strings.HasPrefix(text, "Issue #9 created: https://github.com/x/9") || len(gh.created) != 1 {
		t.Fatal(text)
	}
	text = ReportAPIBug(map[string]any{"title": "sample.save() drops the solvent!", "description": "Again."}, cfg, opt, event)
	if !strings.HasPrefix(text, "An open issue with this title exists already: #7") || len(gh.created) != 1 {
		t.Fatal(text)
	}
	// the event comes first, also when the arguments are incomplete
	events = nil
	text = ReportAPIBug(map[string]any{"title": " ", "description": "x"}, cfg, opt, event)
	if !strings.HasPrefix(text, "Give a title") || len(events) != 1 {
		t.Fatal(text, events)
	}
	// the origin of an eval run reaches the body
	opt.Origin = "in an eval run (task x)"
	ReportAPIBug(map[string]any{"title": "Another bug", "description": "d"}, cfg, opt, nil)
	if body, _ := gh.created[len(gh.created)-1]["body"].(string); !strings.Contains(body, "in an eval run (task x)") {
		t.Fatal(body)
	}
}

func TestReportAPIBugToolsDraftFailureIsAnErrorAnswer(t *testing.T) {
	isolate(t)
	// the issues folder cannot be created: a regular file sits where it should be
	cfg := config.Config{Agent: "api", DeveloperMode: true}
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "chem-assistent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "issues"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("XDG_STATE_HOME") == "" {
		t.Skip("state dir is not XDG_STATE_HOME here")
	}
	text := ReportAPIBug(map[string]any{"title": "t", "description": "d"}, cfg, issues.Options{}, nil)
	if !strings.HasPrefix(text, "Error: ") {
		t.Fatal(text)
	}
}

func TestMCPAdminAndUnknownTool(t *testing.T) { // test_mcp_admin_tools_only_in_mcp_turns (argument parts)
	raw := `{"name": "time", "command": "uvx", "args": ["mcp-server-time"], "env": {"TZ": "UTC"}}`
	call, ok := MCPAdminCall("add_mcp_server", raw, decodeArgs(t, raw))
	if !ok || call.Purpose != "Add the MCP server time" || call.Target != "mcp-add" || call.Tool != "" {
		t.Fatalf("%+v", call)
	}
	var back map[string]any
	if err := json.Unmarshal([]byte(call.Code), &back); err != nil || back["name"] != "time" {
		t.Fatal(call.Code, err)
	}
	if _, ok := MCPAdminCall("list_mcp_servers", "{}", nil); ok {
		t.Error("list is no card")
	}
	if text := UnknownTool("remove_mcp_server", []string{"a", "b"}); !strings.Contains(text, "starts with /mcp") ||
		!strings.HasPrefix(text, "There is no tool remove_mcp_server. Use one of: a, b.") {
		t.Fatal(text)
	}
	if text := UnknownTool("x", []string{"a"}); text != "There is no tool x. Use one of: a." {
		t.Fatal(text)
	}
}

func TestAsciiJSONString(t *testing.T) {
	cases := map[string]string{
		"time":           `"time"`,
		"caf\u00e9":      `"caf\u00e9"`,
		"\U0001f600":     `"\ud83d\ude00"`,
		"a\"b\\c\n\x7f":  `"a\"b\\c\n\u007f"`,
		"\x01\u2028<&>'": `"\u0001\u2028<&>'"`,
	}
	for in, want := range cases {
		if got := asciiJSONString(in); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func TestDidYouMean(t *testing.T) {
	names := []string{"execute_python", "read_file", "list_files", "chemotion_create_collection", "chemotion_get_sample"}
	for name, want := range map[string]string{
		"create_collection": "chemotion_create_collection", "read_fil": "read_file", "list_file": "list_files",
		"get_sampel": "chemotion_get_sample", "zzzzzzzz": "", "read_file": "", "": "", "x": "",
	} {
		if got := DidYouMean(name, names); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
	// A huge name from the model is not compared (no quadratic work, no large allocation).
	if got := DidYouMean("read_file"+strings.Repeat("x", 100000), names); got != "" {
		t.Errorf("huge name: %q, want none", got)
	}
	if d := editDistance(strings.Repeat("a", maxEditLen+1), "ab"); d != maxEditLen+1 {
		t.Errorf("editDistance over the bound: %d", d)
	}
}
