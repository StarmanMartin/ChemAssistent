package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/keystore/keystoretest"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

type settingsEnv struct {
	*SettingsWindow
	installed  []string
	confirmed  bool
	folder     string
	serverELN  string
	installMsg string
	app        *fakeApp
}

// fakeApp is the installed app: nothing real (no systemctl, no process) is touched.
type fakeApp struct {
	mu      sync.Mutex
	running bool
	err     error
	calls   []string
}

func (f *fakeApp) IsRunning() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.running }
func (f *fakeApp) Start() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "start")
	if f.err == nil {
		f.running = true
	}
	return f.err
}
func (f *fakeApp) Stop() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "stop")
	if f.err == nil {
		f.running = false
	}
	return f.err
}

// settingsIsolate: throwaway config, state, workspace and keyring (never the user's).
func settingsIsolate(t *testing.T) *keystoretest.Fake {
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

func seedSettings(t *testing.T, extra ...any) {
	t.Helper()
	d := config.Example()
	d.Set("url", "https://eln.example.org")
	d.Set("user", "mrx")
	d.Set("password", "pw-secret")
	d.Set("chemotion_token", "chemtoken_abc")
	d.Set("ai_token", "ki-secret")
	d.Set("ai_model", "alias.complex-local")
	d.Set("jupyter_url", "http://localhost:8888")
	d.Set("jupyter_token", "jt-secret")
	d.Set("github_token", "gh-secret")
	d.Set("explorer_types", []any{"sample", "reaction"})
	d.Set("mcp_servers", []any{
		config.MCPServer{Name: "filesystem", Command: "npx", Args: []string{"-y", "@modelcontextprotocol/server-filesystem", "/home/me/Data"},
			Env: map[string]string{"LOG": "1"}, Headers: map[string]string{}, Enabled: true}.Entry(),
		config.MCPServer{Name: "search", URL: "https://search.example.org/mcp", Args: []string{}, Env: map[string]string{},
			Headers: map[string]string{"Authorization": "Bearer x"}, Enabled: false}.Entry()})
	for i := 0; i+1 < len(extra); i += 2 {
		d.Set(extra[i].(string), extra[i+1])
	}
	if err := config.SaveRawConfig(d); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()
}

func newSettingsEnv(t *testing.T, modify func(*SettingsOptions)) *settingsEnv {
	t.Helper()
	gtkTest(t)
	e := &settingsEnv{serverELN: "4.0.1", installMsg: "chemotionapi installed (fake)."}
	e.app = &fakeApp{running: true}
	opts := SettingsOptions{
		App:          e.app,
		Confirm:      func(title, detail string) bool { return e.confirmed },
		ChooseFolder: func() string { return e.folder },
		ListTags: func(ctx context.Context, token string) ([]string, error) {
			return []string{"v401.1.1", "v401.0.0", "v312.0.1"}, nil
		},
		ServerVersion: func(ctx context.Context, url string, verify bool) (string, string) { return e.serverELN, "" },
		Install: func(ctx context.Context, o settingsform.InstallOptions) (bool, string) {
			e.installed = append(e.installed, o.Tag)
			_ = os.MkdirAll(paths.WorkspaceDir(), 0o755)
			_ = os.WriteFile(filepath.Join(paths.WorkspaceDir(), "chemotionapi.tag"), []byte(o.Tag+"\n"), 0o644)
			o.Progress("Installing chemotion_api " + o.Tag + " in JupyterLab, this takes a minute...")
			return true, e.installMsg
		},
		OpenURL: func(string) {},
	}
	if modify != nil {
		modify(&opts)
	}
	w, err := NewSettingsWindow(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.SettingsWindow = w
	w.Show()
	t.Cleanup(func() {
		if !w.Closed() {
			w.win.Destroy()
		}
		pumpFor(50 * time.Millisecond)
		w.Wait()
	})
	return e
}

func (e *settingsEnv) settle(t *testing.T) {
	t.Helper()
	pumpFor(100 * time.Millisecond)
	e.Wait()
	pumpFor(100 * time.Millisecond)
}

func (e *settingsEnv) snap(t *testing.T, tab string) {
	t.Helper()
	dir := os.Getenv("CHEMASSISTENT_SHOT_DIR")
	if dir == "" {
		return
	}
	if tab != "" && !e.ShowTab(tab) {
		t.Fatalf("no tab %q", tab)
	}
	pumpFor(250 * time.Millisecond)
	_ = os.MkdirAll(dir, 0o755)
	name := "settings-" + strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(tab, " ", "-"), "/", "-"))
	if err := e.Screenshot(filepath.Join(dir, name+".png")); err != nil {
		t.Error(err)
	}
}

func onDisk(t *testing.T) *config.Map {
	t.Helper()
	raw, err := os.ReadFile(paths.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	m, err := config.ParseMap(raw)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSettingsTabsAndScreenshots(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	if err := lessons.WriteText("## ethanol-density\n2026-11-30 · chemotion_api · abc1234\nUse sample.density, not .molecule.density.\n"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"alias.complex-local"},{"id":"alias.medium-local"},{"id":"alias.simple-local"},{"id":"text-embedding-3"}]}`))
	}))
	defer srv.Close()
	seedSettings(t, "ai_url", srv.URL)
	e := newSettingsEnv(t, nil)
	e.settle(t)

	var titles []string
	for i := 0; i < e.notebook.GetNPages(); i++ {
		p, _ := e.notebook.GetNthPage(i)
		l, _ := e.notebook.GetTabLabelText(p)
		titles = append(titles, l)
	}
	if strings.Join(titles, "|") != "Chemotion|AI agent|JupyterLab|Running code|MCP servers|General|Developer|Lessons" {
		t.Fatalf("tabs %v", titles)
	}
	// The version row: the server's ELN version is preselected, nothing is installed yet.
	if got := e.versionRow.combo.GetActiveID(); got != "4.0.1" {
		t.Fatalf("version combo %q", got)
	}
	if blab(e.versionRow.button) != "Install" || !e.versionRow.button.GetSensitive() {
		t.Fatal("install button")
	}
	if note := lab(e.versionRow.note); !strings.Contains(note, "Your Chemotion (https://eln.example.org) runs ELN 4.0.1.") {
		t.Fatalf("note %q", note)
	}
	// The models loaded at open: three chat models, the embedding one is hidden by "Only chat models".
	if got := lab(e.aiNote); got != "Connection OK: 4 models." {
		t.Fatalf("ai note %q", got)
	}
	if n := e.aiModel.List().Rows(); n != 4 || len(e.aiModel.List().VisibleModels()) != 3 {
		t.Fatalf("models %d visible %v", n, e.aiModel.List().VisibleModels())
	}
	if len(e.MCPServers()) != 2 || lab(e.historyNote) != "0 saved conversations" || e.clearHistory.GetSensitive() {
		t.Fatalf("mcp %d history %q", len(e.MCPServers()), lab(e.historyNote))
	}
	for _, tab := range titles {
		e.snap(t, tab)
	}
}

func TestSettingsAgentRowsAndKeptValues(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t, "gemini_token", "gem-secret", "gemini_model", "gemini-3-flash")
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	visible := func() string {
		var out []string
		for _, f := range []settingsform.AgentField{settingsform.FieldURL, settingsform.FieldToken, settingsform.FieldCommand} {
			if e.agentRows[f][1].ToWidget().GetVisible() {
				out = append(out, string(f))
			}
		}
		return strings.Join(out, ",")
	}
	if visible() != "url,token" || !e.modelsButton.GetVisible() {
		t.Fatalf("api rows %q", visible())
	}
	e.agentCombo.SetActive(1) // gemini
	if visible() != "url,token" || lab(e.aiWarn) == "" || !e.aiWarn.GetVisible() || comboEntryText(e.aiURL) != config.GeminiURL {
		t.Fatalf("gemini rows %q url %q", visible(), comboEntryText(e.aiURL))
	}
	if entryText(e.aiToken) != "gem-secret" || e.aiModel.Text() != "gemini-3-flash" {
		t.Fatal("gemini values")
	}
	e.agentCombo.SetActive(2) // ollama: no token
	if visible() != "url" || e.aiWarn.GetVisible() {
		t.Fatalf("ollama rows %q", visible())
	}
	e.agentCombo.SetActive(3) // claude
	if visible() != "command" || e.modelsButton.GetVisible() || !strings.Contains(lab(e.aiNote), "not available in this version yet") {
		t.Fatalf("claude rows %q: %s", visible(), lab(e.aiNote))
	}
	if e.aiModel.List().Rows() != 3 { // opus, sonnet, haiku
		t.Fatalf("cli models %d", e.aiModel.List().Rows())
	}
	e.agentCombo.SetActive(0) // back: the KI-Toolbox values are still there
	if entryText(e.aiToken) != "ki-secret" || e.aiModel.Text() != "alias.complex-local" || visible() != "url,token" {
		t.Fatalf("api values back: %q %q", entryText(e.aiToken), e.aiModel.Text())
	}
}

func TestSettingsSaveKeepsUnknownKeysAndStoresSecretsInTheKeyring(t *testing.T) {
	kr := settingsIsolate(t)
	seedSettings(t)
	var saved *settingsform.Values
	e := newSettingsEnv(t, func(o *SettingsOptions) {
		o.NoStartup = true
		o.OnSaved = func(v *settingsform.Values) string { saved = v; return "" }
	})
	e.user.SetText("someone-else")
	e.spins["restart_wait"].SetValue(30)
	e.spins["execution_timeout"].SetValue(900)
	e.spins["prompt_width"].SetValue(800)
	e.autoRun.SetActive(1)
	e.hotkey.SetText("<Super>c")
	e.jupyterURL.SetText("http://localhost:9999/lab?token=fromurl")
	e.jupyterToken.SetText("")
	e.developer.SetActive(true)
	e.historyAccess.SetActive(true)
	e.extendedTools.SetActive(true)
	e.onSave()
	pumpUntil(t, "the save", func() bool { return strings.HasPrefix(e.Status(), "Saved.") })
	d := onDisk(t)
	if d.Str("user") != "someone-else" || fmt.Sprint(d.Value("restart_wait")) != "30" {
		t.Fatalf("user %q restart_wait %v", d.Str("user"), d.Value("restart_wait"))
	}
	for _, key := range []string{"execution_timeout", "prompt_width"} {
		if _, ok := d.Value(key).(float64); !ok && d.Value(key) == nil {
			t.Fatalf("%s missing", key)
		}
	}
	if d.Str("auto_run") != "readonly" || d.Str("hotkey") != "<Super>c" || !d.BoolDefault("developer_mode", false) || !d.BoolDefault("history_access", false) || !d.BoolDefault("chemotion_extended_tools", false) {
		t.Fatal("simple fields")
	}
	if d.Str("jupyter_url") != "http://localhost:9999" || entryText(e.jupyterToken) != "fromurl" {
		t.Fatalf("jupyter url %q token field %q", d.Str("jupyter_url"), entryText(e.jupyterToken))
	}
	if !d.Has("explorer_types") || d.Value(config.SecretStoreKey) != config.KeyringMarker {
		t.Fatal("unknown key lost or no keyring marker")
	}
	if d.Str("password") != "" || kr.Secrets()["password"] != "pw-secret" || kr.Secrets()["jupyter_token"] != "fromurl" {
		t.Fatalf("secrets: file %q keyring %v", d.Str("password"), kr.Secrets())
	}
	if saved == nil || saved.Hotkey != "<Super>c" {
		t.Fatal("OnSaved was not called")
	}
	// Mode and restart_wait are what the app's LoadConfig reads.
	cfg, err := config.LoadConfig(config.Options{})
	if err != nil || cfg.RestartWait != 30 || cfg.AutoRun != "readonly" || cfg.ExecutionTimeout != 900 || cfg.PromptWidth != 800 {
		t.Fatalf("%+v %v", cfg, err)
	}
	// An invalid hotkey is refused and nothing is written.
	before := onDisk(t).Str("hotkey")
	e.hotkey.SetText("Blah Blah")
	e.onSave()
	if !strings.Contains(e.Status(), "is not a key: write it like <Control>space or <Super>c.") || onDisk(t).Str("hotkey") != before {
		t.Fatalf("status %q", e.Status())
	}
}

func TestSettingsSaveAfterAFailedKeyringReadDoesNotDeleteSecrets(t *testing.T) {
	kr := settingsIsolate(t)
	seedSettings(t)
	kr.SetFail(true)
	config.ResetForTest()
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	if !e.keyringFailed || !strings.HasPrefix(e.Status(), "Could not read the passwords and tokens from the system keyring (") || entryText(e.password) != "" {
		t.Fatalf("keyringFailed %v status %q", e.keyringFailed, e.Status())
	}
	e.onSave()
	pumpUntil(t, "the refusal", func() bool {
		return strings.HasPrefix(e.Status(), "Not saved: the passwords and tokens in the system keyring cannot be read")
	})
	e.Wait()
	if kr.Secrets()["password"] != "pw-secret" {
		t.Fatal("the secrets were deleted")
	}
	// Unlocked again: Save reads the keyring first, fills the empty fields and saves.
	kr.SetFail(false)
	e.onSave()
	pumpUntil(t, "the save", func() bool { return strings.HasPrefix(e.Status(), "Saved.") })
	if e.keyringFailed || entryText(e.password) != "pw-secret" || entryText(e.chemotionToken) != "chemtoken_abc" {
		t.Fatal("fields not recovered")
	}
	s := kr.Secrets()
	if s["password"] != "pw-secret" || s["ai_token"] != "ki-secret" || s["jupyter_token"] != "jt-secret" || s["github_token"] != "gh-secret" || s["chemotion_token"] != "chemtoken_abc" {
		t.Fatalf("keyring after save: %v", s)
	}
}

func TestSettingsKeyringSwitchMovesSecretsToTheFile(t *testing.T) {
	kr := settingsIsolate(t)
	seedSettings(t)
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	e.settle(t)
	if !strings.Contains(lab(e.secretNote), "system keyring") {
		t.Fatalf("note %q", lab(e.secretNote))
	}
	e.useKeyring.SetActive(false)
	e.settle(t)
	if !strings.Contains(lab(e.secretNote), "config.json (the system keyring is switched off)") {
		t.Fatalf("note %q", lab(e.secretNote))
	}
	e.onSave()
	pumpUntil(t, "the save", func() bool { return strings.HasPrefix(e.Status(), "Saved.") })
	d := onDisk(t)
	if d.Str("password") != "pw-secret" || d.Has(config.SecretStoreKey) || len(kr.Secrets()) != 0 || d.BoolDefault("use_keyring", true) {
		t.Fatalf("file password %q keyring %v", d.Str("password"), kr.Secrets())
	}
}

func TestSettingsVersionRowInstall(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	e := newSettingsEnv(t, nil)
	e.settle(t)
	e.versionRow.combo.SetActiveID("3.1.2")
	if e.versionRow.state.Choice != "3.1.2" || blab(e.versionRow.button) != "Install" {
		t.Fatal("choice")
	}
	e.versionRow.button.Clicked()
	e.settle(t)
	if len(e.installed) != 1 || e.installed[0] != "v312.0.1" {
		t.Fatalf("installed %v", e.installed)
	}
	if got := lab(e.versionRow.note); !strings.HasPrefix(got, "chemotionapi installed (fake).") {
		t.Fatalf("note %q", got)
	}
	if got := e.versionRow.combo.GetActiveID(); got != "3.1.2" || blab(e.versionRow.button) != "Installed" || e.versionRow.button.GetSensitive() {
		t.Fatalf("after the install: %q %q", got, blab(e.versionRow.button))
	}
	// Developer mode lists every release.
	e.developer.SetActive(true)
	if lab(e.versionRow.label) != "chemotion_api version" || e.versionRow.combo.GetActiveID() != "v312.0.1" {
		t.Fatalf("developer row %q %q", lab(e.versionRow.label), e.versionRow.combo.GetActiveID())
	}
	// Typing another URL reads the server's version again after a pause (the stale answer is dropped).
	e.serverELN = "3.1.2"
	e.url.SetText("https://other.example.org")
	pumpFor(settingsform.DetectDelayMS*time.Millisecond + 400*time.Millisecond)
	e.Wait()
	pumpFor(100 * time.Millisecond)
	if e.versionRow.state.Detected != "3.1.2" || e.versionRow.state.ELNURL != "https://other.example.org" {
		t.Fatalf("detected %q from %q", e.versionRow.state.Detected, e.versionRow.state.ELNURL)
	}
}

func TestSettingsInstallNeedsJupyter(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t, "jupyter_url", "")
	e := newSettingsEnv(t, func(o *SettingsOptions) {
		o.Install = settingsform.Install // the real one: it refuses without JupyterLab
	})
	e.settle(t)
	e.versionRow.button.Clicked()
	e.settle(t)
	if got := lab(e.versionRow.note); !strings.HasPrefix(got, settingsform.NoJupyterText) {
		t.Fatalf("note %q", got)
	}
}

func TestSettingsTestConnection(t *testing.T) {
	settingsIsolate(t)
	eln := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/public/ping":
			w.WriteHeader(204)
		case "/about":
			_, _ = w.Write([]byte("<h4>Version: v4.0.1</h4>"))
		case "/api/v1/users/current.json":
			if r.Header.Get("Authorization") == "Bearer chemtoken_abc" {
				_, _ = w.Write([]byte("{}"))
				return
			}
			w.WriteHeader(401)
		default:
			w.WriteHeader(404)
		}
	}))
	defer eln.Close()
	seedSettings(t, "url", eln.URL)
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	e.testButton.Clicked()
	if e.testButton.GetSensitive() || e.Status() != "Connecting..." {
		t.Fatal("running state")
	}
	pumpUntil(t, "the test", func() bool { return strings.HasPrefix(e.Status(), "Connection") })
	if !strings.HasPrefix(e.Status(), "Connection OK: logged in with the API token") || !e.testButton.GetSensitive() {
		t.Fatalf("status %q", e.Status())
	}
	e.chemotionToken.SetText("")
	e.user.SetText("")
	e.password.SetText("")
	e.testButton.Clicked()
	if e.Status() != "Set the Chemotion user in the settings." {
		t.Fatalf("status %q", e.Status())
	}
}

func TestSettingsJupyterTestAndModelsErrors(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t, "jupyter_url", "", "jupyter_token", "")
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	e.testJupyter()
	if lab(e.jupyterNote) != "Set the JupyterLab URL first." {
		t.Fatal(lab(e.jupyterNote))
	}
	e.jupyterURL.SetText("http://127.0.0.1:1")
	e.testJupyter()
	if lab(e.jupyterNote) != "Set the JupyterLab token or password in the settings." {
		t.Fatal(lab(e.jupyterNote))
	}
	e.jupyterToken.SetText("t")
	e.testJupyter()
	pumpUntil(t, "the jupyter test", func() bool { return e.jupyterTestButton.GetSensitive() })
	if !strings.Contains(lab(e.jupyterNote), "127.0.0.1:1") && lab(e.jupyterNote) == "Connecting..." {
		t.Fatal(lab(e.jupyterNote))
	}
	// Models: an unreachable API gives the error and "You can still type a model id."
	e.agentCombo.SetActive(2) // ollama
	setComboEntryText(e.aiURL, "http://127.0.0.1:1/v1")
	e.loadModels()
	pumpUntil(t, "the models", func() bool { return e.modelsButton.GetSensitive() })
	if !strings.HasSuffix(lab(e.aiNote), "\nYou can still type a model id.") {
		t.Fatal(lab(e.aiNote))
	}
}

func TestSettingsMCPEditingAndMerge(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	errLabel, _ := gtk.LabelNew("")
	if e.applyMCPJSON(`{"nope"`, errLabel) {
		t.Fatal("bad JSON accepted")
	}
	if got, _ := errLabel.GetText(); !strings.HasPrefix(got, "Not valid JSON") {
		t.Fatal(got)
	}
	if !e.applyMCPJSON(`{"mcpServers": {"web": {"url": "https://x.example.org/mcp"}}}`, errLabel) || len(e.MCPServers()) != 3 {
		t.Fatalf("servers %d", len(e.MCPServers()))
	}
	// The enable switch of the first row is in the list: switch "filesystem" off.
	e.mcp.SetEnabled("filesystem", false)
	// The assistant saved a server meanwhile (another process): Save keeps it.
	d := onDisk(t)
	list, _ := d.Value("mcp_servers").([]any)
	d.Set("mcp_servers", append(list, config.MCPServer{Name: "added-by-agent", Command: "uvx", Args: []string{}, Env: map[string]string{}, Headers: map[string]string{}, Enabled: true}.Entry()))
	if err := config.SaveRawConfig(withSecrets(d)); err != nil {
		t.Fatal(err)
	}
	e.onSave()
	pumpUntil(t, "the save", func() bool { return strings.HasPrefix(e.Status(), "Saved.") })
	var names []string
	enabled := map[string]bool{}
	for _, item := range onDisk(t).Value("mcp_servers").([]any) {
		m := item.(*config.Map)
		names = append(names, m.Str("name"))
		enabled[m.Str("name")] = m.BoolDefault("enabled", true)
	}
	if strings.Join(names, ",") != "filesystem,search,web,added-by-agent" || enabled["filesystem"] || enabled["search"] || !enabled["web"] {
		t.Fatalf("saved servers %v %v", names, enabled)
	}
}

// withSecrets: config read without the keyring has empty secrets; a test that saves it again must not
// wipe them.
func withSecrets(d *config.Map) *config.Map {
	full := config.ReadRawConfig(config.Options{}).Map
	out := d.Clone()
	for _, k := range config.SecretKeys {
		out.Set(k, full.Str(k))
	}
	return out
}

func TestSettingsLessonsAndHistoryAndTraining(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	if err := lessons.WriteText("## a-lesson\nbody\n"); err != nil {
		t.Fatal(err)
	}
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	buf, _ := e.lessonsView.GetBuffer()
	buf.SetText("## a-lesson\nbody, edited\n")
	// The assistant changes the file meanwhile: the edit is not saved and the file stays.
	if err := lessons.WriteText("## assistant\nnewer\n"); err != nil {
		t.Fatal(err)
	}
	e.onSave()
	pumpUntil(t, "the save", func() bool { return strings.HasPrefix(e.Status(), "Saved.") })
	if !strings.Contains(e.Status(), "The lessons were not saved: the assistant changed them meanwhile.") || !strings.Contains(lessons.ReadText(), "newer") {
		t.Fatalf("status %q file %q", e.Status(), lessons.ReadText())
	}
	// Clearing asks first.
	e.confirmed = false
	e.onClearLessons()
	if lessons.ReadText() == "" {
		t.Fatal("cleared without confirmation")
	}
	e.confirmed = true
	e.onClearLessons()
	if lessons.ReadText() != "" || e.Status() != "Deleted the lessons." {
		t.Fatalf("status %q", e.Status())
	}
	// Training data: Delete is greyed out without records; Export of nothing says so.
	if e.deleteTraining.GetSensitive() || lab(e.trainingNote) != "0 conversations recorded" {
		t.Fatalf("training %q", lab(e.trainingNote))
	}
	e.folder = filepath.Join(t.TempDir(), "export")
	e.onExportTraining()
	pumpUntil(t, "the export", func() bool { return e.exportButton.GetSensitive() })
	if _, err := os.Stat(filepath.Join(e.folder, "README.md")); err != nil {
		t.Fatalf("no export written: %v (%q)", err, lab(e.trainingNote))
	}
}

func TestSettingsTokenLinksAndStubs(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	var opened []string
	e := newSettingsEnv(t, func(o *SettingsOptions) {
		o.NoStartup = true
		o.OpenURL = func(u string) { opened = append(opened, u) }
	})
	e.opts.OpenURL("x")
	if len(opened) != 1 {
		t.Fatal("OpenURL")
	}
	raw, _ := json.Marshal(settingsform.FromData(e.data).Numbers)
	if !strings.Contains(string(raw), `"restart_wait":15`) {
		t.Fatalf("numbers %s", raw)
	}
}

func lab(l *gtk.Label) string { s, _ := l.GetText(); return s }

func blab(b *gtk.Button) string { s, _ := b.GetLabel(); return s }

func TestSettingsMCPDialogAndGeminiScreenshots(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t, "agent", "gemini", "gemini_token", "gem", "gemini_model", "gemini-3-flash")
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	e.snap(t, "AI agent")
	if dir := os.Getenv("CHEMASSISTENT_SHOT_DIR"); dir != "" {
		_ = os.Rename(filepath.Join(dir, "settings-ai-agent.png"), filepath.Join(dir, "settings-ai-agent-gemini.png"))
	}
	var shot string
	e.dialogHook = func(d *gtk.Dialog, kind *gtk.ComboBoxText) {
		glib.TimeoutAdd(400, func() bool {
			if dir := os.Getenv("CHEMASSISTENT_SHOT_DIR"); dir != "" {
				if gw, err := d.GetWindow(); err == nil {
					shot = filepath.Join(dir, "settings-mcp-dialog.png")
					_ = gtkx.WindowPNG(gw, shot)
				}
			}
			d.Response(gtk.RESPONSE_OK)
			return false
		})
	}
	first := e.MCPServers()[0]
	e.editMCPServer(&first) // OK without changes: the server stays as it is, in its place
	if len(e.MCPServers()) != 2 || e.MCPServers()[0].Name != "filesystem" || e.MCPServers()[0].Command != "npx" {
		t.Fatalf("%+v", e.MCPServers())
	}
	if lab(e.mcpNote) != "filesystem: changed. Save to apply." {
		t.Fatal(lab(e.mcpNote))
	}
}

// allWidgets lists every widget below w (as its concrete type).
func allWidgets(w any) []any {
	out := []any{w}
	if c, ok := w.(interface{ GetChildren() *glib.List }); ok {
		c.GetChildren().Foreach(func(item any) {
			if child, ok := item.(*gtk.Widget); ok {
				if cast, err := child.Cast(); err == nil {
					out = append(out, allWidgets(cast)...)
				}
			}
		})
	}
	return out
}

func TestSettingsMCPTestButtonStartsTheServer(t *testing.T) {
	settingsIsolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "fake-server", "version": "1"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(req.ID), "result": result})
	}))
	defer srv.Close()
	seedSettings(t, "mcp_servers", []any{config.MCPServer{Name: "web", URL: srv.URL, Args: []string{}, Env: map[string]string{},
		Headers: map[string]string{}, Enabled: true}.Entry()})
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	var seen []string
	e.dialogHook = func(d *gtk.Dialog, kind *gtk.ComboBoxText) {
		var test *gtk.Button
		for _, w := range allWidgets(d) {
			if button, ok := w.(*gtk.Button); ok && blab(button) == "Test" {
				test = button
			}
		}
		if test == nil {
			t.Error("no Test button")
			d.Response(gtk.RESPONSE_CANCEL)
			return
		}
		glib.TimeoutAdd(100, func() bool { test.Clicked(); return false }) // the dialog is running then
		var poll func() bool
		poll = func() bool {
			if !test.GetSensitive() { // still running
				return true
			}
			for _, w := range allWidgets(d) {
				if l, ok := w.(*gtk.Label); ok && strings.HasPrefix(lab(l), "Works") {
					seen = append(seen, lab(l))
				}
			}
			d.Response(gtk.RESPONSE_CANCEL)
			return false
		}
		glib.TimeoutAdd(300, poll)
	}
	server := e.MCPServers()[0]
	e.editMCPServer(&server)
	e.Wait()
	if len(seen) != 1 || seen[0] != "Works: fake-server 1: 1 tools (echo)." {
		t.Fatalf("note = %v", seen)
	}
}

func TestSettingsCLICheckUsesTheHook(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t, "agent", "claude", "claude_command", "claude")
	old := settingsform.CheckCLI
	t.Cleanup(func() { settingsform.CheckCLI = old })
	settingsform.CheckCLI = func(agent, command string) (string, error) { return "/usr/bin/" + command + ": 2.1.0", nil }
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	if !e.checkButton.GetSensitive() || strings.Contains(lab(e.aiNote), "not available") {
		t.Fatalf("check button %v, note %q", e.checkButton.GetSensitive(), lab(e.aiNote))
	}
	e.checkCommand()
	if !strings.HasPrefix(lab(e.aiNote), "Checking claude") {
		t.Fatal(lab(e.aiNote))
	}
	pumpUntil(t, "the check", func() bool { return strings.HasPrefix(lab(e.aiNote), "Found /usr/bin/claude: 2.1.0. ") })
	e.command.SetText("")
	e.checkCommand()
	if lab(e.aiNote) != "Set the command of "+config.AgentLabels["claude"]+"." {
		t.Fatal(lab(e.aiNote))
	}
	settingsform.CheckCLI = func(string, string) (string, error) { return "", fmt.Errorf("nope") }
	e.command.SetText("x")
	e.checkCommand()
	pumpUntil(t, "the failure", func() bool { return lab(e.aiNote) == "nope" })
}

func svcLabel(e *settingsEnv) string { l, _ := e.svcButton.GetLabel(); return l }

func TestStartStopAppButton(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	e := newSettingsEnv(t, func(o *SettingsOptions) { o.NoStartup = true })
	// The app runs: "Stop app".
	pumpUntil(t, "the label", func() bool { return svcLabel(e) == "Stop app" })
	e.svcButton.Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "stopped", func() bool { return e.Status() == "App stopped (it starts again at next login)." })
	if svcLabel(e) != "Start app" || e.app.IsRunning() || !e.svcButton.GetSensitive() {
		t.Fatalf("after stop: %q running %v", svcLabel(e), e.app.IsRunning())
	}
	e.svcButton.Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "started", func() bool { return e.Status() == "App started." })
	if svcLabel(e) != "Stop app" {
		t.Fatalf("after start: %q", svcLabel(e))
	}
	// A failure is shown with its text and the label follows the real state.
	e.app.mu.Lock()
	e.app.err = errors.New("Unit chem-assistent.service not found.")
	e.app.mu.Unlock()
	e.svcButton.Emit("clicked", glib.TYPE_NONE)
	pumpUntil(t, "failed stop", func() bool {
		return e.Status() == "Could not stop the app: Unit chem-assistent.service not found."
	})
	if svcLabel(e) != "Stop app" {
		t.Fatalf("still running: %q", svcLabel(e))
	}
	if got := strings.Join(e.app.calls, ","); got != "stop,start,stop" {
		t.Fatalf("calls %s", got)
	}
}

// G11: the settings stay in front of the ChemAssistent window they were opened from (the keep-above
// prompt or the main window) by being transient for it; opening them again re-parents and presents the
// same window.
func TestSettingsRaiseAboveTheirWindow(t *testing.T) {
	settingsIsolate(t)
	seedSettings(t)
	e := newSettingsEnv(t, nil)
	owner, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		t.Fatal(err)
	}
	owner.SetKeepAbove(true) // like the prompt
	owner.SetTypeHint(gdk.WINDOW_TYPE_HINT_DIALOG)
	owner.ShowAll()
	t.Cleanup(owner.Destroy)
	transient := func() *gtk.Window {
		p, _ := e.GtkWindow().GetTransientFor()
		return p
	}

	e.Raise(owner)
	pumpFor(100 * time.Millisecond)
	if p := transient(); p == nil || p.Native() != owner.Native() {
		t.Fatalf("transient for %v, want the owner", p)
	}
	if !e.GtkWindow().GetVisible() {
		t.Fatal("not shown")
	}
	// Opened again without an app window (the standalone settings): no parent.
	e.Raise(nil)
	if p := transient(); p != nil {
		t.Fatalf("still transient for %v", p)
	}
	// The window is never its own parent.
	e.Raise(e.GtkWindow())
	if p := transient(); p != nil {
		t.Fatal("transient for itself")
	}
	// Re-parented: destroying the earlier parent leaves the current one.
	other, _ := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	other.ShowAll()
	t.Cleanup(other.Destroy)
	e.Raise(other)
	e.Raise(owner)
	other.Destroy()
	pumpFor(50 * time.Millisecond)
	if p := transient(); p == nil || p.Native() != owner.Native() {
		t.Fatalf("transient for %v after the earlier parent closed", p)
	}
	// A closed owner leaves no dangling parent (cleared on "unrealize", before its native window goes).
	e.Raise(owner)
	owner.Destroy()
	pumpFor(50 * time.Millisecond)
	if p := transient(); p != nil {
		t.Fatal("transient for a destroyed window")
	}
}
