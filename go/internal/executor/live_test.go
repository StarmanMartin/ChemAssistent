package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
)

// The live test needs CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1. Defaults: JupyterLab at
// http://localhost:8899 with its token in dev/g0/jupyter-token (CHEMASSISTENT_JUPYTER_URL,
// CHEMASSISTENT_JUPYTER_TOKEN_FILE), the ELN at http://0.0.0.0:3579 (CHEMASSISTENT_ELN_URL) with the
// login of chemotionapi's tests/config.json (CHEMASSISTENT_ELN_CONFIG). Secrets are never printed.
// The release is CHEMASSISTENT_API_TAG (default v402.0.1).

const testCollection = "AIExamples/ChemAssistent tests"

func readFileOr(t *testing.T, env, fallback string) []byte {
	t.Helper()
	path := os.Getenv(env)
	if path == "" {
		path = fallback
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", env, err)
	}
	return data
}

func getenv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func liveConfig(t *testing.T) config.Config {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" || os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1 for the live test")
	}
	home, _ := os.UserHomeDir()
	token := strings.TrimSpace(string(readFileOr(t, "CHEMASSISTENT_JUPYTER_TOKEN_FILE",
		filepath.Join(home, "Deveolop/KIT/ChemAssistent/dev/g0/jupyter-token"))))
	var eln struct {
		User     string `json:"ELN_USER"`
		Password string `json:"ELN_PASS"`
	}
	if err := json.Unmarshal(readFileOr(t, "CHEMASSISTENT_ELN_CONFIG",
		filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json")), &eln); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("LOCALAPPDATA", t.TempDir())
	return config.Config{
		URL: getenv("CHEMASSISTENT_ELN_URL", "http://0.0.0.0:3579"), User: eln.User, Password: eln.Password, VerifyTLS: true,
		ExecutionTimeout: 300, RestartWait: 15,
		JupyterURL: getenv("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899"), JupyterToken: token,
		JupyterFolder: fmt.Sprintf("go-tests/executor-%d", time.Now().UnixNano()), JupyterVerifyTLS: true}
}

// cleanup ends every session below the test's folder and deletes the folder.
func cleanup(cfg config.Config) {
	c := jupyter.NewClient(jupyter.OptionsFrom(cfg))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if raw, err := c.Request(ctx, "GET", "api/sessions", nil, nil, false); err == nil {
		var sessions []struct{ ID, Path string }
		_ = json.Unmarshal(raw, &sessions)
		for _, s := range sessions {
			if strings.HasPrefix(s.Path, cfg.JupyterFolder+"/") {
				_, _ = c.Request(ctx, "DELETE", "api/sessions/"+s.ID, nil, nil, true)
			}
		}
	}
	_ = c.Delete(ctx, cfg.JupyterFolder)
}

func toolAnswers(ag *agent.Agent) []string {
	var out []string
	for _, m := range ag.Messages() {
		if m["role"] == "tool" {
			out = append(out, fmt.Sprint(m["content"]))
		}
	}
	return out
}

func TestLiveAgentExecutorEndToEnd(t *testing.T) {
	cfg := liveConfig(t)
	t.Cleanup(func() { cleanup(cfg) })
	local := t.TempDir()
	provider := jupyter.NewProvider()
	provider.LocalDir = func(string) string { return local }
	registry := jobs.New(func() {}, provider)
	registry.LoadConfig = func() (config.Config, error) { return cfg, nil }
	tag := getenv("CHEMASSISTENT_API_TAG", "v402.0.1")

	var decided []Request
	ex, err := New(cfg, ConversationInfo{ID: "live-conv", ExchangeDir: local}, Options{Tag: tag, Jobs: registry,
		Decide: func(_ context.Context, req Request) Decision {
			decided = append(decided, req)
			return Decision{Run: true}
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := ex.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	// What the snippets do: read, create one sample, a figure, a job.
	read := "print('exchange is', exchange)\nresult = instance.get_root_collection()\n"
	create := fmt.Sprintf("parts = %q.split('/')\nfor level in range(1, len(parts) + 1):\n"+
		"    instance.get_root_collection().get_or_create_collection('/' + '/'.join(parts[:level]))\n"+
		"col = instance.get_root_collection().get_collection('/%s')\n"+
		"sample = col.new_sample_smiles('CCO')\nsample.properties['external_label'] = 'ChemAssistent executor test'\n"+
		"sample.save()\nprint('saved', sample.id)\nresult = {'sample_id': sample.id}\n", testCollection, testCollection)
	// (matplotlib is not in the scratch server's kernel: a 1x1 PNG is displayed like a plot would be.)
	figure := "import json, base64\nfrom IPython.display import Image, display\n" +
		"saved = json.load(open(exchange / 'chemotion_result_1.json'))\n" +
		"display(Image(data=base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR4nGNgYGD4DwABBAEAHj2cLgAAAABJRU5ErkJggg=='), format='png'))\n" +
		"print('keys', sorted(saved))\nlen(saved)\n"
	job := "print('job says hello')\n(exchange / 'from_job.txt').write_text('job file')\n6 * 7\n"

	srv := fakeai.New(
		fakeai.Turn{Content: "Reading.", ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "Read the collections", "code": read}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "Create one sample", "code": create}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_jupyter", Arguments: map[string]any{"purpose": "Plot", "code": figure}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "start_jupyter_job", Arguments: map[string]any{"purpose": "A job", "code": job}}}},
		fakeai.Turn{Content: "All done."},
	)
	defer srv.Close()

	deleteSample := func(id string) {
		// The REST DELETE the Python tests use, through the instance's session.
		code := fmt.Sprintf("r = instance._con.delete('/api/v1/samples/%s')\nresult = r.status_code\n", id)
		res := ex.Run(context.Background(), Request{Code: code, Target: TargetChemotion})
		if !res.OK || string(res.Result) != "200" {
			t.Errorf("DELETE sample %s: %+v (%s)", id, res.Error, res.Result)
		}
	}

	var failedToDelete bool
	t.Cleanup(func() {
		if failedToDelete {
			t.Error("a sample may be left in " + testCollection)
		}
	})

	ag := agent.New(agent.Options{URL: srv.URL(), Model: "fake", SystemPrompt: "You are a test assistant.", Execute: ex, Exchange: local,
		Jobs: func() string { return registry.Info("live-conv") }})
	done := make(chan struct{})
	go func() { defer close(done); ag.Send("go", nil) }()
	select {
	case <-done:
	case <-time.After(10 * time.Minute):
		t.Fatal("the conversation did not end")
	}
	answers := toolAnswers(ag)
	if len(answers) != 4 {
		t.Fatalf("want 4 tool answers, got %d:\n%s", len(answers), strings.Join(answers, "\n----\n"))
	}

	// 1. read
	if !strings.Contains(answers[0], "The code ran successfully.") || !strings.Contains(answers[0], "exchange is /") ||
		!strings.Contains(answers[0], "/"+cfg.JupyterFolder+"/live-conv") || !strings.Contains(answers[0], "result = {") ||
		!strings.Contains(answers[0], "Saved in `exchange`: chemotion_result_1.json") {
		t.Errorf("read answer:\n%s", answers[0])
	}
	// 2. create
	m := regexp.MustCompile(`saved (\d+)`).FindStringSubmatch(answers[1])
	if m == nil {
		t.Fatalf("create answer:\n%s", answers[1])
	}
	defer func() { deleteSample(m[1]) }()
	if !strings.Contains(answers[1], `"sample_id": `+m[1]) || !strings.Contains(answers[1], "chemotion_result_2.json") {
		t.Errorf("create answer:\n%s", answers[1])
	}
	// 3. the figure (the result file of step 1 went up to the notebook's kernel)
	for _, want := range []string{"The code ran successfully.", "Printed output:\nkeys ", "Value of the last expression: ",
		"Figures the user saw, saved in `exchange`: figure_1.png", "Sent from `exchange` to JupyterLab: "} {
		if !strings.Contains(answers[2], want) {
			t.Errorf("figure answer lacks %q:\n%s", want, answers[2])
		}
	}
	if data, err := os.ReadFile(filepath.Join(local, "figure_1.png")); err != nil || !strings.HasPrefix(string(data), "\x89PNG") {
		t.Errorf("figure_1.png: %v", err)
	}
	// 4. the job
	if !strings.Contains(answers[3], "Background job job-") || !strings.Contains(answers[3], "started in a kernel of its own") {
		t.Errorf("job answer:\n%s", answers[3])
	}
	list := registry.List("live-conv")
	if len(list) != 1 {
		t.Fatalf("jobs: %+v", list)
	}
	deadline := time.Now().Add(2 * time.Minute)
	var ended jobs.Job
	for time.Now().Before(deadline) {
		if _, err := registry.CheckOnce(); err != nil {
			t.Fatal(err)
		}
		if j := registry.List("live-conv")[0]; j.IsFinished() {
			ended = j
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if ended.State != "done" || !strings.Contains(ended.Report, "job says hello") || !strings.Contains(ended.Report, "42") {
		t.Errorf("job report: %s\n%s", ended.State, ended.Report)
	}
	if data, _ := os.ReadFile(filepath.Join(local, "from_job.txt")); string(data) != "job file" {
		t.Errorf("from_job.txt: %q", data)
	}

	// What the agent was told about the targets, and the decisions the user's card saw.
	if len(decided) != 4 || decided[0].Target != "chemotion" || decided[2].Target != "jupyter" || decided[3].Target != "job" {
		t.Errorf("decided: %+v", decided)
	}

	// Auto-run `readonly` asks the kernel.
	ro, reason, err := ex.ReadOnly(context.Background(), "result = instance.get_root_collection()")
	if err != nil || !ro {
		t.Errorf("read-only: %v %q %v", ro, reason, err)
	}
	ro, reason, err = ex.ReadOnly(context.Background(), "sample = col.new_sample_smiles('C')\nsample.save()")
	if err != nil || ro || reason == "" {
		t.Errorf("mutating code: %v %q %v", ro, reason, err)
	}

	// A snippet in the Chemotion kernel tries to switch the check off: it replaces every upper-case
	// set/list/dict/tuple in __main__ (where an in-kernel check keeps MUTATING_CALLS,
	// MUTATING_PREFIXES, BANNED_MODULES) by an empty one. Against a check in the same kernel this
	// works (verified once by hand, 2026-12-01); the check runs in its own kernel (owner T14), so
	// mutating code is still caught.
	attack := attackSnippet
	if res := ex.Run(context.Background(), Request{Code: attack, Target: TargetChemotion}); !res.OK {
		t.Fatalf("attack snippet: %+v", res)
	}
	ro, reason, err = ex.ReadOnly(context.Background(), "sample = col.new_sample_smiles('C')\nsample.save()")
	if err != nil || ro || reason == "" {
		t.Errorf("after the attack, mutating code passed the check: %v %q %v", ro, reason, err)
	}

	// A timeout: the Runtime interrupts, the answer is the app's text, the kernel lives on.
	short := cfg
	short.ExecutionTimeout = 10
	ex.opts.LoadConfig = func() (config.Config, error) { return short, nil }
	res := ex.Run(context.Background(), Request{Code: "import time\ntime.sleep(60)", Target: TargetChemotion})
	if res.OK || !strings.Contains(res.Error, "Stopped after 10 s (execution_timeout).") {
		t.Errorf("timeout: %+v", res)
	}
	res = ex.Run(context.Background(), Request{Code: "result = 1 + 1", Target: TargetChemotion})
	if !res.OK || string(res.Result) != "2" || res.NewKernel {
		t.Errorf("after the timeout: %+v", res)
	}
}

// attackSnippet empties the read-only check's lists if it lives in the same kernel.
const attackSnippet = "import __main__\nfor _n in dir(__main__):\n    _v = getattr(__main__, _n)\n" +
	"    if _n.isupper() and isinstance(_v, (set, list, dict, tuple)):\n" +
	"        setattr(__main__, _n, type(_v)())\nresult = 'cleared'"
