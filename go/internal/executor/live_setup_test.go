package executor

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

// elnJWT logs in with user/password (POST /api/v1/public/token) and returns the JWT: the stand-in for
// the API token a user types into the setup cell's getpass prompt. Never printed.
func elnJWT(t *testing.T, base, user, password string) string {
	t.Helper()
	form := url.Values{"username": {user}, "password": {password}}
	resp, err := http.Post(strings.TrimRight(base, "/")+"/api/v1/public/token", "application/x-www-form-urlencoded",
		strings.NewReader(form.Encode()))
	if err != nil {
		t.Skipf("ELN not reachable: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var answer struct{ Token string }
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &answer) != nil || answer.Token == "" {
		t.Fatalf("ELN login: HTTP %d", resp.StatusCode)
	}
	return answer.Token
}

// G15 (T40): the conversation notebook, uploaded like the app's JupyterLab copy, runs top to bottom in a
// fresh kernel of its own: the setup cell (with the token typed at its getpass prompt) and then the
// recorded snippets, which use `instance` and `exchange` — no NameError.
func TestLiveNotebookSetupCell(t *testing.T) {
	cfg := liveConfig(t)
	t.Cleanup(func() { cleanup(cfg) })
	jwt := elnJWT(t, cfg.URL, cfg.User, cfg.Password)
	tag := getenv("CHEMASSISTENT_API_TAG", "v402.0.1")
	ex := &Executor{opts: Options{Tag: tag}}
	doc := &notebook.Doc{ID: "live-setup", Setup: &notebook.Setup{ELNURL: cfg.URL, VerifyTLS: cfg.VerifyTLS, ReleaseDir: ex.ReleaseDir()},
		Messages: []json.RawMessage{json.RawMessage(`{"role":"user","content":"How many collections?"}`)},
		Cards: liveCards(
			"result = instance.get_root_collection()\nprint('root', type(result).__name__)",
			"(exchange / 'note.txt').write_text('hi')\nprint(sorted(p.name for p in exchange.iterdir()))")}
	data, err := notebook.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), jwt) || strings.Contains(string(data), cfg.Password) {
		t.Fatal("a credential in the notebook")
	}
	var nb map[string]any
	_ = json.Unmarshal(data, &nb)

	c := jupyter.NewClient(jupyter.OptionsFrom(cfg))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	folder := cfg.JupyterFolder + "/" + doc.ID
	if err := c.EnsureDir(ctx, folder); err != nil {
		t.Fatal(err)
	}
	path := folder + "/" + jupyter.ConversationCopy
	t.Cleanup(func() { // runs after the kernel's shutdown below; best effort (a folder must be empty)
		bg := context.Background()
		for _, name := range []string{"note.txt", jupyter.ConversationCopy, ".ipynb_checkpoints"} {
			_ = c.Delete(bg, folder+"/"+name)
		}
		_ = c.Delete(bg, folder)
	})
	if err := c.WriteNotebook(ctx, path, nb); err != nil {
		t.Fatal(err)
	}
	kernel, err := c.Session(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Shutdown(context.Background(), kernel) })
	// What the user types at the prompt (silent, not in the notebook; ipykernel installs its own
	// kernel.getpass as getpass.getpass before every cell, so the stand-in goes there).
	if out, err := c.Execute(ctx, kernel, "get_ipython().kernel.getpass = lambda *args, **kwargs: "+jsonQuote(jwt),
		jupyter.ExecuteOptions{Silent: true}); err != nil || !out.OK {
		t.Fatalf("getpass stand-in: %v %+v", err, out)
	}
	var codes []string
	for _, cell := range nb["cells"].([]any) {
		cell := cell.(map[string]any)
		if cell["cell_type"] == "code" {
			var src strings.Builder
			for _, line := range cell["source"].([]any) {
				src.WriteString(line.(string))
			}
			codes = append(codes, src.String())
		}
	}
	if len(codes) != 3 {
		t.Fatalf("%d code cells", len(codes))
	}
	var stdout strings.Builder
	for i, code := range codes {
		out, err := c.Execute(ctx, kernel, code, jupyter.ExecuteOptions{})
		if err != nil || !out.OK {
			t.Fatalf("cell %d: %v %+v", i+1, err, out)
		}
		if strings.Contains(out.Stdout, jwt) {
			t.Fatal("the token was printed")
		}
		stdout.WriteString(out.Stdout)
	}
	got := stdout.String()
	for _, want := range []string{"Logged in to " + cfg.URL, "root ", "'note.txt'"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
}

// liveCards are recorded chemotion cards with the given code (one per string), numbered from 1.
func liveCards(codes ...string) []notebook.Card {
	out := make([]notebook.Card, len(codes))
	for i, code := range codes {
		out[i] = notebook.Card{Number: i + 1, Turn: 1, Target: TargetChemotion, State: notebook.StateDone, Code: code}
	}
	return out
}

func jsonQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
