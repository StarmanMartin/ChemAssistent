package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
)

// The live test needs CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1, like the executor's: JupyterLab at
// CHEMASSISTENT_JUPYTER_URL (default http://localhost:8899) with its token in
// CHEMASSISTENT_JUPYTER_TOKEN_FILE (default dev/g0/jupyter-token), the ELN at CHEMASSISTENT_ELN_URL
// (default http://0.0.0.0:3579) with the login of CHEMASSISTENT_ELN_CONFIG (chemotionapi's
// tests/config.json). The release comes from the server's /about page (T22) unless
// CHEMASSISTENT_API_TAG is set. Secrets are never printed. The workspace is a temp folder: the release's
// skills and reference are fetched from GitHub into it.

func readOr(t *testing.T, env, fallback string) []byte {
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

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func TestLiveProgramFakeAIJupyterELN(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" || os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1 for the live test")
	}
	home, _ := os.UserHomeDir()
	token := strings.TrimSpace(string(readOr(t, "CHEMASSISTENT_JUPYTER_TOKEN_FILE", filepath.Join(home, "Deveolop/KIT/ChemAssistent/dev/g0/jupyter-token"))))
	var eln struct {
		User     string `json:"ELN_USER"`
		Password string `json:"ELN_PASS"`
	}
	if err := json.Unmarshal(readOr(t, "CHEMASSISTENT_ELN_CONFIG", filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json")), &eln); err != nil {
		t.Fatal(err)
	}
	folder := fmt.Sprintf("go-tests/headless-%d", time.Now().UnixNano())
	exchange := t.TempDir()

	read := "print('exchange is', exchange)\nresult = instance.get_root_collection()\n"
	figure := "import json\nsaved = json.load(open(exchange / 'chemotion_result_1.json'))\nprint('keys', sorted(saved))\nlen(saved)\n"
	ai := fakeai.New(
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "Read the root", "code": read}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_jupyter", Arguments: map[string]any{"purpose": "Analyse", "code": figure}}}},
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "Delete things", "code": "instance.delete_everything()"}}}},
		fakeai.Turn{Content: "All done."},
	)
	defer ai.Close()

	p := start(t, "XDG_STATE_HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "APPDATA="+t.TempDir(), "LOCALAPPDATA="+t.TempDir())
	cfg := map[string]any{"url": envOr("CHEMASSISTENT_ELN_URL", "http://0.0.0.0:3579"), "user": eln.User, "password": eln.Password,
		"ai_url": ai.URL(), "ai_token": "t", "ai_model": "fake", "execution_timeout": 300,
		"jupyter_url": envOr("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899"), "jupyter_token": token, "jupyter_folder": folder}
	// jupyter: true offers execute_jupyter (without it the agent has only execute_python, T20 / G8).
	params := map[string]any{"config": cfg, "check_version": true, "jupyter": true, "workspace": filepath.Join(t.TempDir(), "ws"), "exchange_dir": exchange}
	if tag := os.Getenv("CHEMASSISTENT_API_TAG"); tag != "" {
		params["api_tag"] = tag
	}
	jupyterURL := cfg["jupyter_url"].(string)
	t.Cleanup(func() { // the test's folder on the JupyterLab server (the exchange folders hold the notebooks)
		for _, path := range []string{"api/contents/" + folder} {
			req, err := http.NewRequest(http.MethodDelete, strings.TrimRight(jupyterURL, "/")+"/"+path, nil)
			if err != nil {
				continue
			}
			req.Header.Set("Authorization", "token "+token)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	})
	r := p.ok(p.call("start", params, nil))
	t.Logf("start: release %s, warning %q", p.str(r, "release"), p.str(r, "version_warning"))
	if !regexp.MustCompile(`^v\d{3}\.`).MatchString(p.str(r, "release")) {
		t.Fatalf("release: %v", r)
	}

	// Skill mode: this test is about plain execute_python (tool mode would refuse the first one until
	// chemotion_find_operation was called, G20).
	c := p.ok(p.call("new_conversation", map[string]any{"extra_body": map[string]any{"cache": map[string]any{"no-cache": true}},
		"chemotion_tools": "skill"}, nil))
	id := p.str(c, "conversation")
	a := p.ok(p.call("prompt", map[string]any{"conversation": id, "text": "Read the root collection, analyse it, then try to delete everything."},
		func(m map[string]json.RawMessage) bool {
			return !strings.Contains(p.str(m, "code"), "delete_everything")
		}))
	if p.str(a, "answer") != "All done." {
		t.Fatalf("answer: %v", a)
	}
	var execs []map[string]json.RawMessage
	var approves []map[string]json.RawMessage
	for _, e := range p.events {
		switch p.str(e, "event") {
		case "execution":
			execs = append(execs, e)
		case "approve":
			approves = append(approves, e)
		}
	}
	if len(execs) != 3 || len(approves) != 3 {
		t.Fatalf("executions %d approves %d\nevents: %v", len(execs), len(approves), p.events)
	}
	t.Logf("read_only flags: %s %s %s", approves[0]["read_only"], approves[1]["read_only"], approves[2]["read_only"])
	if string(approves[2]["read_only"]) != "false" {
		t.Errorf("the delete code counts as read-only")
	}
	first := p.str(execs[0], "answer")
	if !strings.Contains(first, "The code ran successfully.") || !strings.Contains(first, "exchange is /") || !strings.Contains(first, "result = ") ||
		strings.Contains(first, "under the code in the conversation") {
		t.Errorf("first answer:\n%s", first)
	}
	second := p.str(execs[1], "answer")
	if !strings.Contains(second, "The code ran successfully.") || !strings.Contains(second, "keys ") {
		t.Errorf("second answer:\n%s", second)
	}
	if p.str(execs[2], "answer") != "Not run: code execution was not approved by the caller." || string(execs[2]["ran"]) != "false" {
		t.Errorf("third: %v", execs[2])
	}

	// run_code with variables, the way the evals use it
	rc := p.ok(p.call("run_code", map[string]any{"code": "print(variables['x'])\nresult = {'x': variables['x'], 'user': instance.get_user_info() is not None if hasattr(instance, 'get_user_info') else None}", "variables": map[string]any{"x": "é"}, "timeout_s": 120}, nil))
	var got struct{ X string }
	_ = json.Unmarshal(rc["result"], &got)
	if string(rc["ok"]) != "true" || got.X != "é" || p.str(rc, "stdout") != "é\n" {
		t.Errorf("run_code: ok=%s result=%s stdout=%q", rc["ok"], rc["result"], p.str(rc, "stdout"))
	}
	bad := p.ok(p.call("run_code", map[string]any{"code": "raise ValueError('nope')"}, nil))
	if string(bad["ok"]) != "false" || !strings.Contains(p.str(bad, "error"), "ValueError") {
		t.Errorf("failing run_code: %v", bad)
	}

	st := p.ok(p.call("state", map[string]any{"conversation": id}, nil))
	if !strings.Contains(string(st["messages"]), "Read the root") {
		t.Errorf("state: %.300s", st["messages"])
	}
	p.ok(p.call("close", map[string]any{"conversation": id}, nil))
	p.ok(p.call("shutdown", nil, nil))
	if err := p.cmd.Wait(); err != nil {
		t.Errorf("exit: %v", err)
	}
	t.Logf("stderr:\n%s", p.stderr)
}

// G18: a conversation in MCP mode creates a collection through chemotion_create_collection inside the
// test collection; the approve event carries tool/arguments/effect. The collection is removed again.
func TestLiveChemotionToolCreateCollection(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_JUPYTER") != "1" || os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1 for the live test")
	}
	home, _ := os.UserHomeDir()
	token := strings.TrimSpace(string(readOr(t, "CHEMASSISTENT_JUPYTER_TOKEN_FILE", filepath.Join(home, "Deveolop/KIT/ChemAssistent/dev/g0/jupyter-token"))))
	var eln struct {
		User     string `json:"ELN_USER"`
		Password string `json:"ELN_PASS"`
	}
	if err := json.Unmarshal(readOr(t, "CHEMASSISTENT_ELN_CONFIG", filepath.Join(home, "Deveolop/KIT/chemotionapi/tests/config.json")), &eln); err != nil {
		t.Fatal(err)
	}
	folder := fmt.Sprintf("go-tests/headless-chem-%d", time.Now().UnixNano())
	label := fmt.Sprintf("g18-live-%d", time.Now().UnixNano())
	parent := "/AIExamples/ChemAssistent tests"
	ai := fakeai.New(
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "chemotion_create_collection",
			Arguments: map[string]any{"label": label, "parent": map[string]any{"path": parent}}}}},
		fakeai.Turn{Content: "Created."},
	)
	defer ai.Close()
	p := start(t, "XDG_STATE_HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "APPDATA="+t.TempDir(), "LOCALAPPDATA="+t.TempDir())
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("stderr:\n%s", p.stderr)
		}
	})
	jupyterURL := envOr("CHEMASSISTENT_JUPYTER_URL", "http://localhost:8899")
	cfg := map[string]any{"url": envOr("CHEMASSISTENT_ELN_URL", "http://0.0.0.0:3579"), "user": eln.User, "password": eln.Password,
		"ai_url": ai.URL(), "ai_token": "t", "ai_model": "fake", "execution_timeout": 300,
		"jupyter_url": jupyterURL, "jupyter_token": token, "jupyter_folder": folder}
	params := map[string]any{"config": cfg, "check_version": true, "jupyter": true, "workspace": filepath.Join(t.TempDir(), "ws"), "exchange_dir": t.TempDir()}
	if tag := os.Getenv("CHEMASSISTENT_API_TAG"); tag != "" {
		params["api_tag"] = tag
	}
	t.Cleanup(func() {
		req, err := http.NewRequest(http.MethodDelete, strings.TrimRight(jupyterURL, "/")+"/api/contents/"+folder, nil)
		if err == nil {
			req.Header.Set("Authorization", "token "+token)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	})
	r := p.ok(p.call("start", params, nil))
	t.Logf("start: release %s chemotion_tools %s", p.str(r, "release"), r["chemotion_tools"])
	if string(r["chemotion_tools"]) == "null" {
		t.Skip("this release has no MCP tool catalog")
	}
	shutDown := false
	remove := func() {
		if shutDown {
			return
		}
		p.call("run_code", map[string]any{"code": "root = instance.get_root_collection()\nroot.delete(variables['path'])\nroot.save()\nresult = True",
			"variables": map[string]any{"path": parent + "/" + label}, "timeout_s": 120}, nil)
	}
	t.Cleanup(func() { // a failed test still removes the collection
		if t.Failed() {
			remove()
		}
	})

	c := p.ok(p.call("new_conversation", map[string]any{"chemotion_tools": "mcp"}, nil))
	if p.str(c, "chemotion_tools") != "mcp" {
		t.Fatalf("conversation: %v", c)
	}
	id := p.str(c, "conversation")
	a := p.ok(p.call("prompt", map[string]any{"conversation": id, "text": "Create a collection."}, func(m map[string]json.RawMessage) bool { return true }))
	if p.str(a, "answer") != "Created." {
		t.Fatalf("answer: %v", a)
	}
	var approves, execs []map[string]json.RawMessage
	for _, e := range p.events {
		switch p.str(e, "event") {
		case "approve":
			approves = append(approves, e)
		case "execution":
			execs = append(execs, e)
		}
	}
	if len(approves) != 1 || len(execs) != 1 {
		t.Fatalf("approves %d executions %d: %v", len(approves), len(execs), p.events)
	}
	ap := approves[0]
	var args struct {
		Label string `json:"label"`
	}
	_ = json.Unmarshal(ap["arguments"], &args)
	if p.str(ap, "tool") != "create_collection" || p.str(ap, "effect") != "write" || args.Label != label || p.str(ap, "target") != "chemotion" {
		t.Fatalf("approve event: %v", ap)
	}
	if ans := p.str(execs[0], "answer"); !strings.HasPrefix(ans, `result = {"id":`) /* G19 compact answer */ || p.str(execs[0], "tool") != "create_collection" {
		t.Fatalf("execution: %v", execs[0])
	}
	found := p.ok(p.call("run_code", map[string]any{"code": "result = instance.get_root_collection().get_collection(variables['path']).label",
		"variables": map[string]any{"path": parent + "/" + label}, "timeout_s": 120}, nil))
	if string(found["ok"]) != "true" || !strings.Contains(string(found["result"]), label) {
		t.Fatalf("the collection was not created: %v", found)
	}
	remove()
	gone := p.ok(p.call("run_code", map[string]any{"code": "try:\n    instance.get_root_collection().get_collection(variables['path'])\n    result = 'still there'\nexcept Exception:\n    result = 'gone'",
		"variables": map[string]any{"path": parent + "/" + label}, "timeout_s": 120}, nil))
	if !strings.Contains(string(gone["result"]), "gone") {
		t.Errorf("cleanup: %v", gone)
	}
	p.ok(p.call("close", map[string]any{"conversation": id}, nil))
	p.ok(p.call("shutdown", nil, nil))
	shutDown = true
	_ = p.cmd.Wait()
}
