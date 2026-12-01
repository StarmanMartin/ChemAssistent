package issues

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

const about = `<h1>Chemotion ELN - About</h1>
<h4>Version: v3.1.2</h4>
<h4>Base revision: b343980cc</h4>
<h4>Current revision: 16d52d961f98576a4e5827bc28ed420bfbf76e1f</h4>`

// server plays the Chemotion /about page and GitHub's issues API.
type server struct {
	*httptest.Server
	mu         sync.Mutex
	openIssues []map[string]any
	created    []map[string]any
	headers    []http.Header
	status     int // when set, /issues answers with it
}

func newServer(t *testing.T) *server {
	s := &server{openIssues: []map[string]any{
		{"number": 7, "title": "Sample.save() drops the solvent", "html_url": "https://github.com/x/7"},
		{"number": 8, "title": "A pull request", "pull_request": map[string]any{}},
	}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.headers = append(s.headers, r.Header.Clone())
		switch {
		case r.URL.Path == "/about":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(about))
		case strings.HasPrefix(r.URL.Path, "/issues") && s.status != 0:
			http.Error(w, "{}", s.status)
		case r.URL.Path == "/issues" && r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(s.openIssues)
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

// setup redirects every folder to temp dirs and returns the server, a config and the options.
func setup(t *testing.T) (*server, config.Config, Options) {
	t.Helper()
	for _, name := range []string{"XDG_STATE_HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(name, t.TempDir())
	}
	workspace := t.TempDir()
	os.WriteFile(filepath.Join(workspace, "chemotionapi.branch"), []byte("version-3\n"), 0o600)
	git := filepath.Join(workspace, "chemotionapi", ".git")
	os.MkdirAll(git, 0o700)
	os.WriteFile(filepath.Join(git, "HEAD"), []byte("abc1234def5678abc1234def5678abc1234def56\n"), 0o600)
	s := newServer(t)
	cfg := config.Config{URL: s.URL, VerifyTLS: true, Agent: "api", AIURL: "http://ai.example/v1", AIModel: "test-model", DeveloperMode: true}
	return s, cfg, Options{Workspace: workspace, GitHubAPI: s.URL + "/issues"}
}

func TestEnvironment(t *testing.T) {
	s, cfg, opt := setup(t)
	rows := map[string]string{}
	for _, row := range Environment(cfg, "test-model (Built-in agent)", opt) {
		rows[row.Key] = row.Value
	}
	if rows["AI model"] != "test-model (Built-in agent)" {
		t.Fatal(rows)
	}
	if want := s.URL + " (version v3.1.2, revision 16d52d961)"; rows["Chemotion instance"] != want {
		t.Fatalf("%q, want %q", rows["Chemotion instance"], want)
	}
	if !strings.HasPrefix(rows["chemotion_api"], "branch version-3 (commit abc1234") {
		t.Fatal(rows["chemotion_api"])
	}
	if len(rows["Date"]) < 4 || rows["Date"][0] < '0' || rows["Date"][0] > '9' {
		t.Fatal(rows["Date"])
	}
}

func TestElnVersionUnreachable(t *testing.T) {
	_, cfg, opt := setup(t)
	cfg.URL = "http://127.0.0.1:9"
	if got := ELNVersion(cfg, opt); !strings.HasPrefix(got, "unknown") {
		t.Fatal(got)
	}
}

func TestModelLabel(t *testing.T) {
	_, cfg, _ := setup(t)
	cfg.AIURL = "http://ai.example/v1"
	if got, want := ModelLabel(cfg), "test-model (Built-in agent · OpenAI-compatible API, http://ai.example/v1)"; got != want {
		t.Fatalf("%q", got)
	}
	cfg.Agent, cfg.AIModel, cfg.AIURL = "claude", "", ""
	if got := ModelLabel(cfg); got != "default model (Claude Code CLI)" {
		t.Fatal(got)
	}
}

func TestReportWithoutTokenGivesALink(t *testing.T) {
	s, cfg, opt := setup(t)
	text, err := Report(cfg, "m", "Collection.get_samples()  fails\non empty", "It raises KeyError.", opt)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "No GitHub token") {
		t.Fatal(text)
	}
	link := text[strings.LastIndex(text, ": ")+2:]
	parsed, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("title") != "Collection.get_samples() fails on empty" {
		t.Fatal(query.Get("title"))
	}
	body := query.Get("body")
	if !strings.HasPrefix(body, "It raises KeyError.") || !strings.Contains(body, "| chemotion_api | branch version-3") {
		t.Fatal(body)
	}
	drafts, _ := filepath.Glob(filepath.Join(paths.IssuesDir(), "*.md"))
	if len(drafts) != 1 || !strings.Contains(text, drafts[0]) {
		t.Fatalf("drafts %v", drafts)
	}
	info, _ := os.Stat(drafts[0])
	if runtimeUnix() && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	saved, _ := os.ReadFile(drafts[0])
	if !strings.HasPrefix(string(saved), "# Collection.get_samples() fails on empty\n\nIt raises KeyError.") {
		t.Fatal(string(saved))
	}
	if len(s.created) != 0 {
		t.Fatal("created without a token")
	}
}

func runtimeUnix() bool { return !paths.Windows }

func TestReportWithTokenCreatesTheIssue(t *testing.T) {
	s, cfg, opt := setup(t)
	cfg.GithubToken = "ghp_test"
	text, _ := Report(cfg, "m", "Reaction.save() loses the yield", "Steps ...", opt)
	if !strings.HasPrefix(text, "Issue #9 created: https://github.com/x/9") {
		t.Fatal(text)
	}
	if s.created[0]["title"] != "Reaction.save() loses the yield" || !strings.Contains(s.created[0]["body"].(string), "| Chemotion instance |") {
		t.Fatal(s.created)
	}
	if got := s.headers[len(s.headers)-1].Get("Authorization"); got != "Bearer ghp_test" {
		t.Fatal(got)
	}
}

func TestReportWithTokenFindsAnOpenDuplicate(t *testing.T) {
	s, cfg, opt := setup(t)
	cfg.GithubToken = "ghp_test"
	text, _ := Report(cfg, "m", "sample.save() drops the solvent!", "Again.", opt)
	if !strings.HasPrefix(text, "An open issue with this title exists already: #7") {
		t.Fatal(text)
	}
	if len(s.created) != 0 {
		t.Fatal("created a duplicate")
	}
}

func TestReportWhenGitHubRefuses(t *testing.T) {
	s, cfg, opt := setup(t)
	cfg.GithubToken = "bad"
	s.status = 403
	text, _ := Report(cfg, "m", "A bug", "Broken.", opt)
	if !strings.HasPrefix(text, "GitHub refused the issue (HTTP 403: Forbidden). The report was saved as ") || !strings.Contains(text, "issues/new?") {
		t.Fatal(text)
	}
	opt.GitHubAPI = "http://127.0.0.1:9/issues"
	text, _ = Report(cfg, "m", "A bug", "Broken.", opt)
	if !strings.HasPrefix(text, "GitHub could not be reached (") {
		t.Fatal(text)
	}
}

func TestReportNeedsTitleAndDescription(t *testing.T) {
	_, cfg, opt := setup(t)
	text, _ := Report(cfg, "m", " ", "x", opt)
	if !strings.HasPrefix(text, "Give a title") {
		t.Fatal(text)
	}
	text, _ = Report(cfg, "m", "t", "  ", opt)
	if !strings.HasPrefix(text, "Give a title") {
		t.Fatal(text)
	}
}

func TestReportOrigin(t *testing.T) {
	_, cfg, opt := setup(t)
	opt.Origin = "in an eval run (task x)"
	Report(cfg, "m", "A bug", "Broken.", opt)
	drafts, _ := filepath.Glob(filepath.Join(paths.IssuesDir(), "*.md"))
	saved, _ := os.ReadFile(drafts[0])
	if !strings.Contains(string(saved), "**Environment** (reported by ChemAssistent in an eval run (task x))") {
		t.Fatal(string(saved))
	}
}

func TestDraftNameUsesTheTimeAndASlug(t *testing.T) {
	setup(t)
	old := now
	now = func() time.Time { return time.Date(2026, 12, 1, 9, 5, 7, 0, time.UTC) }
	defer func() { now = old }()
	path, err := SaveDraft("Sample.save() — fails!", "body")
	if err != nil || filepath.Base(path) != "20261201-090507-sample-save-fails.md" {
		t.Fatal(path, err)
	}
	path, _ = SaveDraft("???", "body")
	if !strings.HasSuffix(path, "-issue.md") {
		t.Fatal(path)
	}
}

func TestLongBodiesAreClippedInTheLink(t *testing.T) {
	link, clipped := NewIssueLink("t", strings.Repeat("x", MaxURLBodyChars+10))
	if !clipped || len(link) >= 3*MaxURLBodyChars {
		t.Fatal(clipped, len(link))
	}
	if _, clipped := NewIssueLink("t", "short"); clipped {
		t.Fatal("short body clipped")
	}
}

func TestTokenUrlsAskForIssuesOnly(t *testing.T) {
	parsed, _ := url.Parse(TokenURL())
	query := parsed.Query()
	if query.Get("issues") != "write" || query.Get("target_name") != strings.SplitN(Repo, "/", 2)[0] {
		t.Fatal(query)
	}
	if len(query.Get("name")) > 40 || len(query.Get("description")) > 1024 {
		t.Fatal("name or description too long")
	}
	for key := range query {
		switch key {
		case "name", "description", "target_name", "expires_in", "issues":
		default:
			t.Fatalf("unexpected parameter %s", key)
		}
	}
	classic, _ := url.Parse(ClassicTokenURL())
	if classic.Query().Get("scopes") != "public_repo" {
		t.Fatal(classic.Query())
	}
}
