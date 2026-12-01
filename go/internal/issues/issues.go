// Package issues reports chemotion_api bugs in developer mode (port of
// issues.py, standard library only).
//
// With developer_mode on, the agent reports every bug it finds in
// chemotion_api with its report_api_bug tool. The report gets an environment
// section the agent cannot get wrong: the date, the AI model, the Chemotion
// instance (URL and the version from its public /about page) and the
// installed chemotion_api branch or tag with its commit.
//
// Every report is saved as Markdown in paths.IssuesDir(). With a github_token
// it is also created as an issue of the chemotionapi repository (unless an
// open issue has the same title); without one the agent gets a link to
// GitHub's new-issue form with title and body filled in, for the user to submit.
//
// Difference from Python: the environment table has no "package <version>"
// part (Python read it from pip's metadata; Go has no Python package).
package issues

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Repo and the GitHub URLs (issues.REPO, API_URL, NEW_ISSUE_URL).
const (
	Repo        = apiversions.Repo
	APIURL      = "https://api.github.com/repos/" + Repo + "/issues"
	NewIssueURL = "https://github.com/" + Repo + "/issues/new"
	// MaxURLBodyChars: browsers and GitHub refuse very long URLs, so the prefilled body is clipped.
	MaxURLBodyChars = 6000
	MaxTitleChars   = 120
	MaxBodyChars    = 20000
	Timeout         = 15 * time.Second
	// GitHub's forms for a new token, prefilled for creating issues only. The
	// repository itself cannot be preselected for a fine-grained token, and
	// those work on a public repository only for members of its organization;
	// everybody else needs a classic token with public_repo (which can write
	// more than issues).
	TokenName        = "ChemAssistent bug reports"
	TokenDescription = "ChemAssistent creates the chemotion_api bugs it finds as issues of " + Repo + "."
	TokenDays        = 366 // the longest GitHub allows
	// DeveloperOrigin is who found the bug, in the environment heading.
	DeveloperOrigin = "in developer mode"
)

// Options are what Python takes as arguments or patches in tests.
type Options struct {
	// Workspace is the conversation's workspace (chemotion_api version); "" = unknown.
	Workspace string
	// Origin says who found the bug, e.g. "in an eval run (task x)"; "" = DeveloperOrigin.
	Origin string
	// GitHubAPI is the issues endpoint; "" = APIURL (tests: an httptest server).
	GitHubAPI string
	// HTTP is the client for GitHub and /about; nil = a client with Timeout.
	HTTP *http.Client
}

func (o Options) api() string {
	if o.GitHubAPI != "" {
		return o.GitHubAPI
	}
	return APIURL
}

func (o Options) client(verifyTLS bool) *http.Client {
	if o.HTTP != nil {
		return o.HTTP
	}
	client := &http.Client{Timeout: Timeout}
	if !verifyTLS {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user switched verification off
		client.Transport = transport
	}
	return client
}

// pyQuote encodes query pairs in the given order like urllib.parse.urlencode.
func pyQuery(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, url.QueryEscape(pairs[i])+"="+url.QueryEscape(pairs[i+1]))
	}
	return strings.Join(parts, "&")
}

// TokenURL is GitHub's form for a fine-grained token with only Issues: read and write.
func TokenURL() string {
	return "https://github.com/settings/personal-access-tokens/new?" + pyQuery(
		"name", TokenName, "description", TokenDescription, "target_name", strings.SplitN(Repo, "/", 2)[0],
		"expires_in", strconv.Itoa(TokenDays), "issues", "write")
}

// ClassicTokenURL is GitHub's form for a classic token with the public_repo scope.
func ClassicTokenURL() string {
	return "https://github.com/settings/tokens/new?" + pyQuery("scopes", "public_repo", "description", TokenName)
}

var revisionPattern = regexp.MustCompile(`Current revision:\s*([0-9a-f]{7,40})`)

// ELNVersion is the Chemotion ELN's version and revision from its public
// /about page ("v3.1.2, revision 16d52d961"), or "unknown (...)".
func ELNVersion(cfg config.Config, opt Options) string {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL+"/about", nil)
	if err != nil {
		return fmt.Sprintf("unknown (/about: %v)", err)
	}
	response, err := opt.client(cfg.VerifyTLS).Do(request)
	if err != nil {
		return fmt.Sprintf("unknown (/about: %v)", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 500_000))
	if err != nil {
		return fmt.Sprintf("unknown (/about: %v)", err)
	}
	page := string(bytes.ToValidUTF8(body, []byte("�")))
	version := apiversions.ParseELNVersion(page)
	if version == "" {
		return "unknown (/about names no version)"
	}
	if match := revisionPattern.FindStringSubmatch(page); match != nil {
		return "v" + version + ", revision " + match[1][:min(9, len(match[1]))]
	}
	return "v" + version
}

// APIVersion is the installed chemotion_api: branch or tag and commit.
func APIVersion(workspace string) string {
	label := "unknown"
	commit := ""
	if workspace != "" {
		if l := apiversions.InstalledLabel(workspace); l != "" {
			label = l
		}
		commit = lessons.APICommit(workspace)
	}
	if commit != "" {
		return fmt.Sprintf("%s (commit %s)", label, commit)
	}
	return label
}

// ModelLabel is the model and who runs it, e.g. "alias.complex-local
// (Built-in agent · OpenAI-compatible API, https://ki-toolbox.scc.kit.edu/api/v1)".
func ModelLabel(cfg config.Config) string {
	where := cfg.Agent
	if label, ok := config.AgentLabels[cfg.Agent]; ok {
		where = label
	}
	cli := false
	for _, a := range config.CLIAgents {
		cli = cli || a == cfg.Agent
	}
	if !cli && cfg.AIURL != "" {
		where += ", " + cfg.AIURL
	}
	return fmt.Sprintf("%s (%s)", config.ModelName(cfg.AIModel), where)
}

// Row is one line of the environment table.
type Row struct{ Key, Value string }

var now = time.Now

// Environment is the table the agent cannot get wrong.
func Environment(cfg config.Config, model string, opt Options) []Row {
	return []Row{
		{"Date", now().Format("2006-01-02 15:04 -0700")},
		{"AI model", model},
		{"Chemotion instance", fmt.Sprintf("%s (version %s)", cfg.URL, ELNVersion(cfg, opt))},
		{"chemotion_api", APIVersion(opt.Workspace)},
	}
}

// Compose is the issue body: the description, then the environment table.
func Compose(description string, rows []Row, origin string) string {
	if origin == "" {
		origin = DeveloperOrigin
	}
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = fmt.Sprintf("| %s | %s |", row.Key, strings.ReplaceAll(row.Value, "|", "/"))
	}
	return fmt.Sprintf("%s\n\n---\n\n**Environment** (reported by ChemAssistent %s)\n\n| | |\n|---|---|\n%s\n",
		strings.TrimSpace(description), origin, strings.Join(lines, "\n"))
}

var slugPattern = regexp.MustCompile(`[^a-z0-9]+`)

// SaveDraft writes the report as Markdown into paths.IssuesDir() and returns the path.
func SaveDraft(title, body string) (string, error) {
	slug := strings.Trim(slugPattern.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if len(slug) > 50 {
		slug = slug[:50]
	}
	if slug == "" {
		slug = "issue"
	}
	dir := paths.IssuesDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, now().Format("20060102-150405")+"-"+slug+".md")
	if err := os.WriteFile(path, []byte("# "+title+"\n\n"+body), 0o600); err != nil {
		return "", err
	}
	_ = os.Chmod(path, 0o600)
	return path, nil
}

// httpError is GitHub answering with an error status.
type httpError struct{ code int }

func (e *httpError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.code, http.StatusText(e.code))
}

func github(opt Options, token, target string, data any, out any) error {
	var body io.Reader
	method := http.MethodGet
	if data != nil {
		raw, err := json.Marshal(data)
		if err != nil {
			return err
		}
		body, method = bytes.NewReader(raw), http.MethodPost
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	for key, value := range map[string]string{
		"Authorization": "Bearer " + token, "Accept": "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28", "Content-Type": "application/json", "User-Agent": "ChemAssistent",
	} {
		request.Header.Set(key, value)
	}
	response, err := opt.client(true).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode >= 400 {
		return &httpError{response.StatusCode}
	}
	return json.Unmarshal(raw, out)
}

var nonWord = regexp.MustCompile(`[^\p{L}\p{N}_]+`)

func same(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(nonWord.ReplaceAllString(s, " "))) }
	return norm(a) == norm(b)
}

// Issue is the part of GitHub's issue JSON the app reads.
type Issue struct {
	Number      int            `json:"number"`
	Title       string         `json:"title"`
	HTMLURL     string         `json:"html_url"`
	PullRequest map[string]any `json:"pull_request"`
}

// FindOpen is an open issue (not a pull request) with the same title, or nil.
func FindOpen(opt Options, token, title string) (*Issue, error) {
	for page := 1; page <= 3; page++ {
		var issues []Issue
		if err := github(opt, token, fmt.Sprintf("%s?state=open&per_page=100&page=%d", opt.api(), page), nil, &issues); err != nil {
			return nil, err
		}
		for i := range issues {
			if issues[i].PullRequest == nil && same(issues[i].Title, title) {
				return &issues[i], nil
			}
		}
		if len(issues) < 100 {
			break
		}
	}
	return nil, nil
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// NewIssueLink is GitHub's new-issue form with title and body; clipped says the body was cut.
func NewIssueLink(title, body string) (link string, clipped bool) {
	clipped = utf8.RuneCountInString(body) > MaxURLBodyChars
	if clipped {
		body = clip(body, MaxURLBodyChars) + "\n\n…(clipped, the full report is in the saved file)"
	}
	return NewIssueURL + "?" + pyQuery("title", title, "body", body), clipped
}

// Report saves (and with a token creates) the issue; the text tells the agent
// what happened. The error is only a failed draft file (Python raises there too).
func Report(cfg config.Config, model, title, description string, opt Options) (string, error) {
	title = clip(strings.Join(strings.Fields(title), " "), MaxTitleChars)
	if title == "" || strings.TrimSpace(description) == "" {
		return "Give a title and a description (what you did, the code, what you expected, what happened).", nil
	}
	body := Compose(clip(description, MaxBodyChars), Environment(cfg, model, opt), opt.Origin)
	draft, err := SaveDraft(title, body)
	if err != nil {
		return "", err
	}
	problem := ""
	if cfg.GithubToken != "" {
		existing, err := FindOpen(opt, cfg.GithubToken, title)
		if err == nil && existing != nil {
			return fmt.Sprintf("An open issue with this title exists already: #%d %s. Nothing was created; tell the user (with the link). Saved locally as %s.",
				existing.Number, existing.HTMLURL, draft), nil
		}
		if err == nil {
			var created Issue
			err = github(opt, cfg.GithubToken, opt.api(), map[string]string{"title": title, "body": body}, &created)
			if err == nil {
				return fmt.Sprintf("Issue #%d created: %s. Tell the user (with the link). Saved locally as %s.",
					created.Number, created.HTMLURL, draft), nil
			}
		}
		var refused *httpError
		if errors.As(err, &refused) {
			problem = fmt.Sprintf("GitHub refused the issue (HTTP %d: %s). ", refused.code, http.StatusText(refused.code))
		} else {
			problem = fmt.Sprintf("GitHub could not be reached (%v). ", err)
		}
	} else {
		problem = "No GitHub token is set in the settings, so the issue was not created. "
	}
	link, clipped := NewIssueLink(title, body)
	note := ""
	if clipped {
		note = "; the body is clipped there"
	}
	return fmt.Sprintf("%sThe report was saved as %s. Give the user this link to submit it on GitHub (title and body are filled in%s): %s",
		problem, draft, note, link), nil
}
