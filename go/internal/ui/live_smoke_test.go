package ui

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// The acceptance smoke test of G5: the real app.App (executor.New, no fakes) and the real Source against a
// JupyterLab and the test ELN, with the scripted fakeai as the AI.
//
//	CHEMASSISTENT_JUPYTER=1 CHEMASSISTENT_ELN=1 CHEMASSISTENT_GTK_TESTS=1 CHEMASSISTENT_SHOT_DIR=<dir> \
//	  env -u WAYLAND_DISPLAY GDK_BACKEND=x11 xvfb-run -a -s "-screen 0 1600x1000x24" \
//	  go test ./internal/ui -run TestLiveSmoke -count=1 -v -timeout 20m
//
// Variables (all optional): CHEMASSISTENT_JUPYTER_URL (default http://localhost:8899),
// CHEMASSISTENT_JUPYTER_TOKEN_FILE (default dev/g0/jupyter-token of the repository),
// CHEMASSISTENT_ELN_URL (http://0.0.0.0:3579), CHEMASSISTENT_ELN_CONFIG (~/Deveolop/KIT/chemotionapi/tests/config.json),
// CHEMASSISTENT_ELN_COLLECTION (FIXED: a collection with elements). Config and state are throwaway; the
// chemotion_api releases go to the Jupyter server's ~/.chemassistent/chemotionapi/ as designed. The test
// reads the token and the password in code and never logs them.

// onTimeout (when set) records the state of a stuck step.
var onTimeout func()

// pumpLong is pumpUntil with a limit for live work.
func pumpLong(t *testing.T, what string, limit time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			if onTimeout != nil {
				onTimeout()
			}
			t.Fatalf("timed out waiting for %s", what)
		}
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// kernelIDs lists the server's kernels (the smoke test starts and ends with none).
func kernelIDs(t *testing.T, base, token string) []string {
	t.Helper()
	req, _ := http.NewRequest("GET", strings.TrimRight(base, "/")+"/api/kernels", nil)
	req.Header.Set("Authorization", "token "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var list []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("api/kernels: %v", err)
	}
	var ids []string
	for _, k := range list {
		ids = append(ids, k.ID)
	}
	return ids
}

func TestLiveSmoke(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_JUPYTER") == "" || os.Getenv("CHEMASSISTENT_ELN") == "" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 CHEMASSISTENT_ELN=1 CHEMASSISTENT_GTK_TESTS=1 (a JupyterLab and the test ELN)")
	}
	gtkTest(t)
	jupURL := envOr("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899")
	home, _ := os.UserHomeDir()
	tokenFile := envOr("CHEMASSISTENT_JUPYTER_TOKEN_FILE", filepath.Join(home, "Deveolop/KIT/ChemAssistent/dev/g0/jupyter-token"))
	tokenRaw, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	jupToken := strings.TrimSpace(string(tokenRaw))
	elnURL := envOr("CHEMASSISTENT_ELN_URL", "http://0.0.0.0:3579")
	elnConfig := envOr("CHEMASSISTENT_ELN_CONFIG", filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json"))
	var login struct {
		User string `json:"ELN_USER"`
		Pass string `json:"ELN_PASS"`
	}
	raw, err := os.ReadFile(elnConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &login); err != nil || login.User == "" {
		t.Fatalf("%s has no ELN_USER", elnConfig)
	}
	collection := envOr("CHEMASSISTENT_ELN_COLLECTION", "FIXED")
	if before := kernelIDs(t, jupURL, jupToken); len(before) != 0 {
		t.Fatalf("the Jupyter server has %d kernels before the test; stop them first", len(before))
	}
	t.Cleanup(func() { // whatever is left (a failed test) must not stay on the shared server
		for _, id := range kernelIDs(t, jupURL, jupToken) {
			req, _ := http.NewRequest("DELETE", strings.TrimRight(jupURL, "/")+"/api/kernels/"+id, nil)
			req.Header.Set("Authorization", "token "+jupToken)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
			t.Errorf("kernel %s was left running", id)
		}
	})

	settingsIsolate(t)
	fai := fakeai.New(
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{
			"purpose": "List the root collections",
			"code":    "result = [{'collection': c.label} for c in instance.get_root_collection().children][:8]"}}}},
		fakeai.Turn{Content: "These are the first collections of your Chemotion."})
	defer fai.Close()
	d := config.Example()
	d.Set("url", elnURL)
	d.Set("user", login.User)
	d.Set("password", login.Pass)
	d.Set("ai_url", fai.URL())
	d.Set("ai_token", "scripted")
	d.Set("ai_model", "model-a")
	d.Set("jupyter_url", jupURL)
	d.Set("jupyter_token", jupToken)
	d.Set("jupyter_folder", "ChemAssistentSmoke")
	d.Set("auto_run", "off")
	if err := config.SaveRawConfig(d); err != nil {
		t.Fatal(err)
	}
	config.ResetForTest()

	// 0. the throwaway workspace gets the release of the ELN (4.0.1) through the real installer, as the
	// Explorer's "Change to <release>" would
	t.Log("step 0: installing v401.1.1 on the Jupyter server and into the throwaway workspace")
	install := settingsform.ExplorerInstall()
	if install == nil {
		t.Fatal("ExplorerInstall is nil with a configured JupyterLab")
	}
	ok, text := install("v401.1.1")
	t.Log(text)
	if !ok {
		t.Fatalf("install: %s", text)
	}

	// the real app and the real Explorer source
	a := app.NewApp(app.Deps{LoadOptions: config.Options{MainThread: true}}, nil)
	defer a.Close(10 * time.Second)
	src := eln.NewSource(eln.Options{})
	defer src.Close()
	rec := newLayoutRecorder()
	w, err := NewWindow(a, Options{Source: src, Install: settingsform.ExplorerInstall(),
		LayoutSaver: rec.saver, LoadLayout: func() any { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	pw := &panelWindow{Window: w, saved: rec}
	closed := false
	closeWindow := func() {
		if !closed {
			closed = true
			w.Close()
			pumpFor(500 * time.Millisecond)
		}
	}
	defer closeWindow()

	// 1. the prompt, then the question; the fake AI asks for a read-only snippet
	pw.OpenPrompt()
	pumpFor(300 * time.Millisecond)
	w.SetPromptText("List the root collections of my Chemotion.")
	pw.shot(t, "live-1-prompt")
	w.Submit()
	pumpLong(t, "the code card", 2*time.Minute, func() bool { return w.Active() != nil && w.Active().Waiting() == 1 })
	pw.shot(t, "live-2-card")

	// 2. Run: the snippet runs in the Chemotion kernel on the Jupyter server
	onTimeout = func() {
		t.Logf("stuck: chat %v", labelTexts(w.Chat()))
		t.Logf("stuck: chat busy=%v working=%v remaining=%d", w.Chat().Busy(), w.Conversation().Working(), fai.Remaining())
		pw.shot(t, "live-stuck")
	}
	defer func() { onTimeout = nil }()
	run := findButton(w.Chat(), "Run")
	if run == nil {
		t.Fatal("no Run button")
	}
	click(run)
	pumpLong(t, "the answer", 4*time.Minute, func() bool {
		return fai.Remaining() == 0 && !w.Chat().Busy() && !w.Conversation().Working() && hasText(w.win, "first collections")
	})
	pumpFor(500 * time.Millisecond)
	if !hasText(w.win, "Your Chemotion runs ELN") { // the ELN line differs from the installed v401: the note of the start
		t.Logf("no version note in the chat")
	}
	if !hasText(w.Chat(), "Ran in") || findButton(w.Chat(), "Copy JSON") == nil {
		t.Errorf("the result page: %v", labelTexts(w.Chat()))
	}
	// the result table's rows are not labels: the saved result file in the exchange folder has the data
	files, _ := filepath.Glob(filepath.Join(paths.ExchangeDir(), "*", "chemotion_result_1.json"))
	if len(files) != 1 || !strings.Contains(readFile(t, files[0]), collection) {
		t.Errorf("exchange result files %v", files)
	}
	pw.shot(t, "live-3-result")

	// 3. the Explorer lists the ELN; an element of the collection opens in Details
	ex := w.Explorer()
	pumpLong(t, "the collection "+collection, time.Minute, func() bool { return ex.find(uilogic.KindCollection, collection) != nil })
	ex.expand(t, collection)
	pumpLong(t, "elements", time.Minute, func() bool { return ex.count(uilogic.KindElement) > 0 })
	pumpFor(300 * time.Millisecond)
	pw.shot(t, "live-4-explorer")
	selection, _ := ex.view.GetSelection()
	selection.SelectPath(ex.viewPath(ex.find(uilogic.KindElement, "")))
	pumpLong(t, "the detail view", time.Minute, func() bool {
		return !hasText(w.Details().Content(), uilogic.EmptyHint) && len(findButtonTip2(w.Details().Content())) > 0
	})
	pumpFor(500 * time.Millisecond)
	pw.shot(t, "live-5-details")
	t.Logf("details: %v", labelTexts(w.Details().Content()))

	// 4. the settings install the newest 4.0.2 release on the Jupyter server (the real default installer)
	closeWindow()
	var se *settingsEnv
	se = newSettingsEnv(t, func(o *SettingsOptions) { o.Install = nil; o.ListTags = nil; o.ServerVersion = nil })
	se.ShowTab("Chemotion")
	pumpLong(t, "the version list", 2*time.Minute, func() bool { return se.versionRow.listed && se.versionRow.combo.GetActiveID() != "" })
	se.versionRow.combo.SetActiveID("4.0.2")
	pumpFor(300 * time.Millisecond)
	// The newest release of the 4.0.2 line (v402.0.1 until chemotion_api v402.1.0 came out).
	want := se.versionRow.state.SelectedRef(se.versionRow.chosen())
	if !strings.HasPrefix(want, "v402.") {
		t.Fatalf("the choice is %q (ref %q)", se.versionRow.chosen(), want)
	}
	settingsShot(t, se, "live-6-settings-ready")
	click(se.versionRow.button)
	pumpFor(1500 * time.Millisecond)
	settingsShot(t, se, "live-7-settings-installing")
	pumpLong(t, "the install", 6*time.Minute, func() bool { return !se.versionRow.state.Busy })
	pumpFor(500 * time.Millisecond)
	settingsShot(t, se, "live-8-settings-installed")
	if got := se.versionRow.state.InstallText; !strings.Contains(got, want+" installed") {
		t.Errorf("install text %q", got)
	}
	if tag := strings.TrimSpace(readFile(t, filepath.Join(paths.WorkspaceDir(), "chemotionapi.tag"))); tag != want {
		t.Errorf("workspace tag %q", tag)
	}
	t.Logf("settings note: %s", se.versionRow.state.Note())
	se.win.Destroy()
	pumpFor(100 * time.Millisecond)
	se.Wait()

	// 5. nothing is left on the server
	pumpFor(time.Second)
	if left := kernelIDs(t, jupURL, jupToken); len(left) != 0 {
		t.Logf("kernels still there right after the close: %d; waiting", len(left))
		deadline := time.Now().Add(20 * time.Second)
		for len(kernelIDs(t, jupURL, jupToken)) != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Second)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// findButtonTip2 returns the Details panel's buttons (a loaded view has the refresh button).
func findButtonTip2(w gtk.IWidget) []*gtk.Button {
	var out []*gtk.Button
	walk(w, func(x gtk.IWidget) {
		if b, ok := x.(*gtk.Button); ok {
			out = append(out, b)
		}
	})
	return out
}

func settingsShot(t *testing.T, se *settingsEnv, name string) {
	t.Helper()
	if dir := shotDir(t); dir != "" {
		pumpFor(250 * time.Millisecond)
		if err := se.Screenshot(filepath.Join(dir, name+".png")); err != nil {
			t.Error(err)
		}
		t.Log("screenshot", name)
	}
}
