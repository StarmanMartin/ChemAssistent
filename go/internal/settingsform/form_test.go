package settingsform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
)

// isolate puts config, state and keyring into throwaway places (never the user's).
func isolate(t *testing.T) *keystoretest.Fake {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("CHEMASSISTENT_WORKSPACE", filepath.Join(t.TempDir(), "workspace"))
	for _, name := range []string{config.PasswordEnv, config.AITokenEnv, config.GeminiTokenEnv} {
		t.Setenv(name, "")
	}
	config.ResetForTest()
	t.Cleanup(config.ResetForTest)
	return keystoretest.Install(t)
}

func TestSecretsCoverEverySecretKey(t *testing.T) {
	v := FromData(config.Example())
	var got []string
	for k := range v.Secrets() {
		got = append(got, k)
	}
	want := append([]string(nil), config.SecretKeys...)
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("form secrets %v, config.SecretKeys %v", got, want)
	}
}

func TestApplyKeepsUnknownKeysAndRoundTrips(t *testing.T) {
	data := config.Example()
	data.Set("explorer_types", []any{"sample"})
	data.Set("dock_layout", config.MapOf("x", 1))
	data.Set("url", "https://eln.example.org/")
	v := FromData(data)
	v.Numbers["execution_timeout"] = 5 // below the bound
	v.JupyterURL = "http://localhost:8888/lab?token=abc"
	v.Normalize()
	if v.JupyterURL != "http://localhost:8888" || v.JupyterToken != "abc" {
		t.Fatalf("jupyter url split: %q %q", v.JupyterURL, v.JupyterToken)
	}
	if v.URL != "https://eln.example.org" || v.Numbers["execution_timeout"] != 10 || v.JupyterFolder != config.DefaultJupyterFolder {
		t.Fatalf("normalize: %+v", v)
	}
	out := v.Merged(data)
	if !out.Has("explorer_types") || !out.Has("dock_layout") {
		t.Fatal("unknown keys were dropped")
	}
	if out.Value("restart_wait") != config.DefaultRestartWait {
		t.Fatalf("restart_wait = %v", out.Value("restart_wait"))
	}
	if data.Str("jupyter_token") != "" {
		t.Fatal("Merged changed its base")
	}
}

func TestNumbersFromOddValues(t *testing.T) {
	d := config.MapOf("execution_timeout", "abc", "restart_wait", 0.0, "prompt_width", float64(99999))
	v := FromData(d)
	if v.Numbers["execution_timeout"] != config.DefaultExecutionTimeout || v.Numbers["restart_wait"] != 1 || v.Numbers["prompt_width"] != 4000 {
		t.Fatalf("%v", v.Numbers)
	}
}

func TestAgentValuesKeptPerAgent(t *testing.T) {
	data := config.Example()
	data.Set("ai_token", "ki")
	data.Set("gemini_token", "gem")
	v := FromData(data)
	if v.Agent != "api" || v.Fields().Token != "ki" || v.Fields().URL != config.KIToolboxURL {
		t.Fatalf("%+v", v.Fields())
	}
	f := v.Fields()
	f.Model = " my-model "
	f.URL = "https://x.test/v1/"
	v.SwitchAgent(f, "gemini")
	if v.Fields().Token != "gem" || v.Fields().URL != config.GeminiURL {
		t.Fatalf("gemini fields %+v", v.Fields())
	}
	v.SwitchAgent(v.Fields(), "claude")
	if !HasField("claude", FieldCommand) || HasField("claude", FieldURL) || HasField("ollama", FieldToken) {
		t.Fatal("rows per agent")
	}
	if v.Fields().Command != "claude" {
		t.Fatalf("command %q", v.Fields().Command)
	}
	out := v.Merged(data)
	if out.Str("ai_model") != "my-model" || out.Str("ai_url") != "https://x.test/v1" || out.Str("agent") != "claude" || out.Str("ai_token") != "ki" {
		t.Fatalf("saved %v", out.Keys())
	}
}

func TestRecoverSecretsFillsOnlyEmptyFields(t *testing.T) {
	fake := isolate(t)
	_ = fake
	data := config.Example()
	data.Set("password", "pw")
	data.Set("ai_token", "ki")
	data.Set("gemini_token", "gem")
	data.Set("github_token", "gh")
	data.Set("chemotion_token", "ct")
	if err := config.SaveRawConfig(data); err != nil {
		t.Fatal(err)
	}
	raw := config.ReadRawConfig(config.Options{Retry: true})
	if raw.KeyringProblem != "" {
		t.Fatal(raw.KeyringProblem)
	}
	v := FromData(config.Example()) // the form opened while the keyring failed: empty secrets
	v.Password = "typed"
	if p := v.RecoverSecrets(raw); p != "" {
		t.Fatal(p)
	}
	if v.Password != "typed" || v.GithubToken != "gh" || v.ChemotionToken != "ct" ||
		v.AgentValues["ai_token"] != "ki" || v.AgentValues["gemini_token"] != "gem" {
		t.Fatalf("recovered: %+v %v", v.Password, v.AgentValues)
	}
}

func TestRecoverSecretsRefusesWhileTheKeyringFails(t *testing.T) {
	fake := isolate(t)
	data := config.Example()
	data.Set("password", "pw")
	if err := config.SaveRawConfig(data); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
	fake.SetFail(true)
	raw := config.ReadRawConfig(config.Options{Retry: true})
	if raw.KeyringProblem == "" {
		t.Fatal("the keyring should fail")
	}
	v := FromData(raw.Map)
	if p := v.RecoverSecrets(raw); !strings.HasPrefix(p, "Not saved: the passwords and tokens in the system keyring cannot be read (") {
		t.Fatalf("problem %q", p)
	}
	// ... and it works again once the keyring answers.
	fake.SetFail(false)
	raw = config.ReadRawConfig(config.Options{Retry: true})
	if p := v.RecoverSecrets(raw); p != "" || v.Password != "pw" {
		t.Fatalf("%q %q", p, v.Password)
	}
}

func TestSaveProblemAndText(t *testing.T) {
	isolate(t)
	d := config.Example()
	if p := SaveProblem(d); !strings.Contains(p, "Chemotion URL") {
		t.Fatal(p)
	}
	d.Set("url", "https://eln.example.org")
	d.Set("chemotion_token", "t")
	d.Set("ai_token", "k")
	if p := SaveProblem(d); p != "" {
		t.Fatal(p)
	}
	d.Set("jupyter_url", "http://j")
	if p := SaveProblem(d); !strings.Contains(p, "JupyterLab token") {
		t.Fatal(p)
	}
	if SavedText("") != "Saved. Applies to the next conversation." || !strings.HasPrefix(SavedText("x"), "Saved. x") {
		t.Fatal(SavedText(""))
	}
}

func TestLessonsSaveRefusesANewerFile(t *testing.T) {
	isolate(t)
	if err := lessons.WriteText("# mine\n"); err != nil {
		t.Fatal(err)
	}
	orig := lessons.ReadText()
	cur, problem := SaveLessons(orig, orig)
	if cur != orig || problem != "" {
		t.Fatal("unchanged text is no save")
	}
	cur, problem = SaveLessons("# edited\n", orig)
	if problem != "" || !strings.Contains(cur, "edited") {
		t.Fatalf("%q %q", cur, problem)
	}
	// The assistant changed the file meanwhile.
	if err := lessons.WriteText("# the assistant's\n"); err != nil {
		t.Fatal(err)
	}
	cur, problem = SaveLessons("# edited again\n", orig)
	if !strings.HasPrefix(problem, "The lessons were not saved: the assistant changed them meanwhile.") || cur != orig {
		t.Fatalf("%q %q", cur, problem)
	}
	if !strings.Contains(lessons.ReadText(), "assistant's") {
		t.Fatal("the newer file was overwritten")
	}
}

func TestVersionRowNonDeveloper(t *testing.T) {
	s := &VersionState{Tags: []string{"v401.1.1", "v401.0.0", "v312.0.1", "v312.0.0"}, InstalledTag: "v312.0.1", Detected: "4.0.1", ELNURL: "https://eln"}
	items, active := s.Items()
	if len(items) != 2 || active != "4.0.1" {
		t.Fatalf("%v %q", items, active)
	}
	if items[0].Label != "4.0.1 → chemotionapi v401.1.1" || items[1].Label != "3.1.2 → chemotionapi v312.0.1 (installed)" {
		t.Fatalf("%v", items)
	}
	if label, ok := s.Button(active); label != "Install" || !ok {
		t.Fatal(label, ok)
	}
	if label, ok := s.Button("3.1.2"); label != "Installed" || ok {
		t.Fatal(label, ok)
	}
	if s.SelectedRef("4.0.1") != "v401.1.1" {
		t.Fatal(s.SelectedRef("4.0.1"))
	}
	note := s.Note()
	for _, want := range []string{"Installed: chemotionapi v312.0.1 (for ELN 3.1.2).", "Your Chemotion (https://eln) runs ELN 4.0.1.", "Install v401.1.1."} {
		if !strings.Contains(note, want) {
			t.Fatalf("note lacks %q:\n%s", want, note)
		}
	}
	if strings.Contains(note, "Settings") {
		t.Fatal("the hint to the settings is dropped here")
	}
	s.Choice = "3.1.2"
	if _, active := s.Items(); active != "3.1.2" {
		t.Fatal("the user's choice wins")
	}
}

func TestVersionRowDeveloperAndStates(t *testing.T) {
	s := &VersionState{Tags: []string{"v401.1.1", "v312.0.1"}, Developer: true, InstalledTag: "v312.0.1"}
	items, active := s.Items()
	if len(items) != 2 || active != "v312.0.1" || items[1].Label != "v312.0.1 (installed)" || s.RowLabel() != "chemotion_api version" {
		t.Fatalf("%v %q", items, active)
	}
	if !strings.Contains(s.Note(), "2 released versions.") {
		t.Fatal(s.Note())
	}
	loading := &VersionState{Busy: true}
	if !strings.Contains(loading.Note(), "Loading the released versions...") {
		t.Fatal(loading.Note())
	}
	failed := &VersionState{ListError: "offline"}
	if !strings.Contains(failed.Note(), "Cannot list the released versions: offline") {
		t.Fatal(failed.Note())
	}
	none := &VersionState{}
	if !strings.Contains(none.Note(), "No released version found.") || !strings.Contains(none.Note(), "Installed: unknown.") {
		t.Fatal(none.Note())
	}
	branch := &VersionState{Tags: []string{"v401.1.1"}, InstalledBranch: "dev", InstalledTag: "v401.1.1", Detected: "4.0.1"}
	if !strings.Contains(branch.Note(), "Installed: branch dev.") {
		t.Fatal(branch.Note())
	}
	if _, ok := branch.Button("4.0.1"); !ok {
		t.Fatal("a branch install is replaced by the tag")
	}
	nearest := &VersionState{Tags: []string{"v312.0.1"}, Detected: "3.2.0", ELNURL: "u"}
	if !strings.Contains(nearest.Note(), "no release for it yet, the nearest lower one is for ELN 3.1.2") {
		t.Fatal(nearest.Note())
	}
}

func TestParseMCPServers(t *testing.T) {
	servers, err := ParseMCPServers(`{"mcpServers": {"file system": {"command": "npx", "args": ["-y", "pkg", "/home/me/My Data"], "env": {"K": "v"}},
		"web": {"url": "https://example.org/mcp", "headers": {"Authorization": "Bearer x"}, "disabled": true}}}`)
	if err != nil || len(servers) != 2 {
		t.Fatalf("%v %v", servers, err)
	}
	if servers[0].Name != "file-system" || servers[0].Command != "npx" || servers[0].Env["K"] != "v" || !servers[0].Enabled {
		t.Fatalf("%+v", servers[0])
	}
	if servers[1].URL == "" || servers[1].Enabled {
		t.Fatalf("%+v", servers[1])
	}
	if got := MCPSummary(servers[0]); got != `npx -y pkg "/home/me/My Data" (env: K)` {
		t.Fatalf("%q", got)
	}
	if got := MCPSummary(servers[1]); got != "https://example.org/mcp (headers: Authorization)" {
		t.Fatalf("%q", got)
	}
	single, err := ParseMCPServers(`{"name": "one", "command": "uvx"}`)
	if err != nil || len(single) != 1 || single[0].Name != "one" {
		t.Fatalf("%v %v", single, err)
	}
	for text, want := range map[string]string{
		`nope`:                    "Not valid JSON",
		`{}`:                      "No MCP server found in the JSON.",
		`{"x": {"url": "x://y"}}`: "the URL must start with http",
		`{"x": {"url": "http://a", "type": "sse"}}`: "old SSE transport",
		`[3]`: "must be a JSON object",
		`{"x": {"command": "a", "url": "http://a"}}`: "either a command or a URL",
	} {
		if _, err := ParseMCPServers(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", text, err, want)
		}
	}
}

func TestMCPEditCollect(t *testing.T) {
	e := MCPEdit{Name: "files", Enabled: true, Command: " npx ", Args: "-y\n\npkg\n", Env: "A=1\nB = 2"}
	s, problem := e.Collect([]string{"other"})
	if problem != "" || s.Command != "npx" || len(s.Args) != 2 || s.Env["B"] != "2" {
		t.Fatalf("%+v %q", s, problem)
	}
	back := MCPEditOf(s, false)
	if back.Args != "-y\npkg" || back.Env != "A=1\nB=2" || back.HTTP {
		t.Fatalf("%+v", back)
	}
	if _, p := (MCPEdit{Name: "files", Command: "x", Env: "oops"}).Collect(nil); !strings.Contains(p, "is no variable: write NAME=value.") {
		t.Fatal(p)
	}
	if _, p := (MCPEdit{Name: "h", HTTP: true, URL: "https://a", Headers: "nocolon"}).Collect(nil); !strings.Contains(p, "is no header: write Name: value.") {
		t.Fatal(p)
	}
	if _, p := e.Collect([]string{"files"}); p != "There is already a server named files." {
		t.Fatal(p)
	}
	if _, p := (MCPEdit{Name: "a__b", Command: "x"}).Collect(nil); !strings.HasSuffix(p, ".") || !strings.Contains(p, "no valid MCP server name") {
		t.Fatal(p)
	}
	if _, p := (MCPEdit{Name: "n"}).Collect(nil); !strings.Contains(p, "either a command or a URL") {
		t.Fatal(p)
	}
}

func TestMCPListPutMergeRemove(t *testing.T) {
	a := config.MCPServer{Name: "a", Command: "x", Enabled: true}
	b := config.MCPServer{Name: "b", Command: "y", Enabled: true}
	l := NewMCPList([]config.MCPServer{a, b})
	l.Put(config.MCPServer{Name: "a2", Command: "z", Enabled: true}, "a")
	if strings.Join(l.Names(), ",") != "a2,b" {
		t.Fatal(l.Names())
	}
	l.SetEnabled("b", false)
	if l.Servers[1].Enabled {
		t.Fatal("switch")
	}
	l.Remove("a2")
	// The assistant saved c while the window was open; b was removed here on purpose (known), a2 too.
	if !l.MergeSaved([]config.MCPServer{a, b, {Name: "c", Command: "q", Enabled: true}}) {
		t.Fatal("merge")
	}
	if strings.Join(l.Names(), ",") != "b,c" {
		t.Fatal(l.Names())
	}
	if l.MergeSaved([]config.MCPServer{{Name: "c"}}) {
		t.Fatal("c is known now")
	}
}

func fakeELN(t *testing.T, tokenOK, passwordOK bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/public/ping":
			w.WriteHeader(204)
		case "/about":
			_, _ = w.Write([]byte("<h4>Version: v4.0.1</h4>"))
		case "/api/v1/users/current.json":
			if tokenOK && r.Header.Get("Authorization") == "Bearer good" {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			w.WriteHeader(401)
		case "/api/v1/public/token":
			if passwordOK {
				w.WriteHeader(201)
				_, _ = w.Write([]byte(`{"token":"jwt"}`))
				return
			}
			w.WriteHeader(401)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTestChemotion(t *testing.T) {
	ctx := context.Background()
	srv := fakeELN(t, true, true)
	if got := TestChemotion(ctx, srv.URL, "", "", "good", true); !strings.HasPrefix(got, "Connection OK: logged in with the API token") {
		t.Fatal(got)
	}
	if got := TestChemotion(ctx, srv.URL, "me", "pw", "bad", true); !strings.HasPrefix(got, "Connection OK: logged in as me") {
		t.Fatal(got)
	}
	refused := fakeELN(t, false, false)
	if got := TestChemotion(ctx, refused.URL, "me", "pw", "", true); got != "Connection OK, but the login failed: check the API token or user and password." {
		t.Fatal(got)
	}
	if got := TestChemotion(ctx, refused.URL, "", "", "bad", true); !strings.Contains(got, "login failed") {
		t.Fatal(got)
	}
	srv.Close()
	if got := TestChemotion(ctx, srv.URL, "me", "pw", "", true); !strings.HasPrefix(got, "Connection failed: ") {
		t.Fatal(got)
	}
}

func TestLoadModelsAndNote(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"b"},{"id":"a"}]}`))
	}))
	defer srv.Close()
	t.Setenv(config.AITokenEnv, "from-env")
	r := LoadModels(context.Background(), "api", AgentFields{URL: srv.URL})
	if r.Error != "" || strings.Join(r.Models, ",") != "a,b" || auth != "Bearer from-env" {
		t.Fatalf("%+v %q", r, auth)
	}
	if ModelsNote(r, "c") != "Connection OK: 2 models. “c” is not among them." || ModelsNote(r, "a") != "Connection OK: 2 models." {
		t.Fatal(ModelsNote(r, "c"))
	}
	if got := LoadModels(context.Background(), "api", AgentFields{}); got.Error != "Set the API URL first." {
		t.Fatal(got)
	}
	if got := ModelsNote(ModelsResult{Error: "boom"}, ""); got != "boom\nYou can still type a model id." {
		t.Fatal(got)
	}
	if got := ModelsNote(ModelsResult{}, ""); got != "The API lists no models. You can still type a model id." {
		t.Fatal(got)
	}
	if LoadModels(context.Background(), "claude", AgentFields{}).Error != "" {
		t.Fatal("CLI agents have no model list")
	}
}

func TestTestJupyterProblems(t *testing.T) {
	if got := TestJupyter(context.Background(), &Values{}); got != "Set the JupyterLab URL first." {
		t.Fatal(got)
	}
	if got := TestJupyter(context.Background(), &Values{JupyterURL: "http://j"}); got != "Set the JupyterLab token or password in the settings." {
		t.Fatal(got)
	}
}

func TestInstallWithoutJupyterAndWithFailures(t *testing.T) {
	ok, text := Install(context.Background(), InstallOptions{Tag: "v401.1.1", Workspace: t.TempDir()})
	if ok || text != NoJupyterText {
		t.Fatal(ok, text)
	}
	ok, text = Install(context.Background(), InstallOptions{Tag: "main"})
	if ok || !strings.Contains(text, "is no chemotionapi version") {
		t.Fatal(ok, text)
	}
	var progress []string
	ok, text = Install(context.Background(), InstallOptions{Tag: "v401.1.1", Workspace: t.TempDir(),
		Progress: func(s string) { progress = append(progress, s) },
		Open:     func(context.Context) (kernel.Kernel, func(), error) { return nil, nil, os.ErrPermission }})
	if ok || !strings.HasPrefix(text, "Installing v401.1.1 failed: ") || len(progress) != 1 {
		t.Fatal(ok, text, progress)
	}
}

func TestNotesAndPlurals(t *testing.T) {
	if HistoryNote(1) != "1 saved conversation" || HistoryNote(3) != "3 saved conversations" {
		t.Fatal("plural")
	}
	if TrainingNoteText("", 0) != "0 conversations recorded" || TrainingNoteText("Exporting…", 4) != "Exporting…" {
		t.Fatal("training note")
	}
	if !strings.Contains(AgentNotes["api"], "https://ki-toolbox.scc.kit.edu.") && !strings.Contains(AgentNotes["api"], "ki-toolbox.scc.kit.edu") {
		t.Fatal(AgentNotes["api"])
	}
	if !URLUsable("https://a.b") || URLUsable("a.b") || URLUsable("http://a b") {
		t.Fatal("URLUsable")
	}
	_ = os.Getenv
}

// Numbers read from config.json are json.Number in a config.Map: the form shows the saved value, not the
// default (a Save would otherwise write the default back).
func TestIntValueReadsSavedNumbers(t *testing.T) {
	v, err := config.ParseJSON([]byte(`{"execution_timeout": 777, "restart_wait": 40.0, "prompt_width": 99999}`))
	if err != nil {
		t.Fatal(err)
	}
	m := v.(*config.Map)
	want := map[string]int{"execution_timeout": 777, "restart_wait": 40, "prompt_width": 4000}
	for _, f := range NumberFields {
		if got := IntValue(m, f.Key, f.Lower, f.Upper); got != want[f.Key] {
			t.Errorf("%s: %d, want %d", f.Key, got, want[f.Key])
		}
	}
}

func TestExtendedToolsSwitchRoundTrips(t *testing.T) {
	data := config.Example()
	data.Set("chemotion_tools", "skill")
	v := FromData(data)
	if v.ChemotionExtendedTools {
		t.Fatal("default must be off")
	}
	v.ChemotionExtendedTools = true
	out := v.Merged(data)
	if !out.BoolDefault("chemotion_extended_tools", false) || out.Str("chemotion_tools") != "skill" {
		t.Fatalf("extended %v tools %q", out.Value("chemotion_extended_tools"), out.Str("chemotion_tools"))
	}
}
