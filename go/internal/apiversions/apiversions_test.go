package apiversions

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

var refNames = []string{"0.3.32", "v312.0.1", "v312.0.10", "v312.0.9", "v99.1", "version-3", "v1000.0.0"}

// github is a fake GitHub API: tags in pages of two (Link header), branches
// in one page, with ETags; it counts the requests.
type github struct {
	*httptest.Server
	requests atomic.Int32
	fail     atomic.Int32 // a status to answer with instead
	ratelim  atomic.Bool
	seen     atomic.Value // last Authorization header
}

func newGithub(t *testing.T) *github {
	t.Helper()
	g := &github{}
	mux := http.NewServeMux()
	listing := func(names []string, perPage int, kind string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			g.requests.Add(1)
			g.seen.Store(r.Header.Get("Authorization"))
			if g.ratelim.Load() {
				w.Header().Set("X-RateLimit-Remaining", "0")
				w.Header().Set("X-RateLimit-Reset", "1900000000")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"API rate limit exceeded"}`))
				return
			}
			if status := int(g.fail.Load()); status != 0 {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"message":"Not Found"}`))
				return
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page == 0 {
				page = 1
			}
			if r.Header.Get("If-None-Match") == `"v1"` && page == 1 {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			start, end := (page-1)*perPage, page*perPage
			if end < len(names) {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/Chemotion/chemotionapi/%s?per_page=100&page=%d>; rel="next", <%s/x>; rel="last"`, g.URL, kind, page+1, g.URL))
			} else {
				end = len(names)
			}
			if page == 1 {
				w.Header().Set("ETag", `"v1"`)
			}
			var out []map[string]any
			for _, name := range names[start:end] {
				out = append(out, map[string]any{"name": name, "commit": map[string]any{"sha": "abc"}})
			}
			_ = json.NewEncoder(w).Encode(out)
		}
	}
	mux.HandleFunc("/repos/Chemotion/chemotionapi/tags", listing(refNames, 2, "tags"))
	mux.HandleFunc("/repos/Chemotion/chemotionapi/branches", listing([]string{"version-3", "main", "dev"}, 100, "branches"))
	mux.HandleFunc("/about", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(about)) })
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

func (g *github) client() *Client { return &Client{BaseURL: g.URL, CacheTTL: -1} }

func TestUsableTags(t *testing.T) {
	for tag, want := range map[string]bool{"v312.0.1": true, "v1000": true, "v99.1": false, "0.3.32": false, "version-3": false} {
		if Usable(tag) != want {
			t.Errorf("%s", tag)
		}
	}
}

func TestListTagsNewestFirst(t *testing.T) {
	g := newGithub(t)
	got, err := g.client().ListTags(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"v1000.0.0", "v312.0.10", "v312.0.9", "v312.0.1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if g.requests.Load() != 4 { // 7 tags, two per page
		t.Errorf("%d requests", g.requests.Load())
	}
}

func TestListRefsWithBranches(t *testing.T) {
	g := newGithub(t)
	tags, branches, err := g.client().ListRefs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) != 4 || !reflect.DeepEqual(branches, []string{"dev", "main", "version-3"}) {
		t.Errorf("%v %v", tags, branches)
	}
}

func TestListTagsErrors(t *testing.T) {
	g := newGithub(t)
	g.fail.Store(404)
	_, err := g.client().ListTags(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "Not Found") {
		t.Errorf("%v", err)
	}
	g.fail.Store(0)
	g.ratelim.Store(true)
	_, err = g.client().ListTags(context.Background())
	if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "token") {
		t.Errorf("%v", err)
	}
	if _, ok := err.(*VersionError); !ok {
		t.Errorf("%T", err)
	}
	// With a token the advice is left out and the token is sent.
	c := g.client()
	c.Token = "tok"
	_, err = c.ListTags(context.Background())
	if err == nil || strings.Contains(err.Error(), "token") || g.seen.Load() != "Bearer tok" {
		t.Errorf("%v %v", err, g.seen.Load())
	}
}

func TestListTagsUnreachableAndTimeout(t *testing.T) {
	port := freePort(t)
	c := &Client{BaseURL: "http://127.0.0.1:" + port, CacheTTL: -1, Timeout: 2 * time.Second}
	if _, err := c.ListTags(context.Background()); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Errorf("%v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer slow.Close()
	c = &Client{BaseURL: slow.URL, CacheTTL: -1, Timeout: 100 * time.Millisecond}
	if _, err := c.ListTags(context.Background()); err == nil || !strings.Contains(err.Error(), "did not answer within") {
		t.Errorf("%v", err)
	}
}

func TestTheClientCaches(t *testing.T) {
	g := newGithub(t)
	c := &Client{BaseURL: g.URL, CacheTTL: time.Hour}
	for i := 0; i < 3; i++ {
		if _, err := c.ListTags(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if g.requests.Load() != 4 {
		t.Errorf("fresh answers were fetched again: %d requests", g.requests.Load())
	}
	// Without a TTL it asks again, with the ETag: one request, answered 304.
	c.CacheTTL = -1
	tags, err := c.ListTags(context.Background())
	if err != nil || len(tags) != 4 || g.requests.Load() != 5 {
		t.Errorf("%v %v %d", tags, err, g.requests.Load())
	}
}

func TestInstalledTag(t *testing.T) {
	dir := t.TempDir()
	if InstalledTag(dir) != "" {
		t.Error("nothing installed")
	}
	_ = os.WriteFile(filepath.Join(dir, TagName), []byte("v312.0.1\n"), 0o644)
	if InstalledTag(dir) != "v312.0.1" || InstalledLabel(dir) != "v312.0.1" {
		t.Error(InstalledTag(dir))
	}
	_ = os.WriteFile(filepath.Join(dir, TagName), []byte("version-3\n"), 0o644)
	if InstalledTag(dir) != "" {
		t.Error("not a usable tag")
	}
	_ = os.WriteFile(filepath.Join(dir, BranchName), []byte("version-3\n"), 0o644)
	if InstalledBranch(dir) != "version-3" || InstalledLabel(dir) != "branch version-3" {
		t.Error(InstalledLabel(dir))
	}
}

func TestDefaultTag(t *testing.T) {
	t.Setenv(TagEnv, "")
	tags := []string{"v313.0.0", "v312.0.1"}
	check := func(current, want string) {
		t.Helper()
		if got, err := DefaultTag(tags, current); err != nil || got != want {
			t.Errorf("%q: %q %v", current, got, err)
		}
	}
	check("", "v313.0.0")
	check("v312.0.1", "v312.0.1") // an update keeps the version
	check("v311.0.0", "v313.0.0") // no longer released
	t.Setenv(TagEnv, "v313.0.0")
	check("v312.0.1", "v313.0.0")
	t.Setenv(TagEnv, "v400.0.0")
	if _, err := DefaultTag(tags, "v312.0.1"); err == nil || !strings.Contains(err.Error(), "not a released version") {
		t.Errorf("%v", err)
	}
}

func TestMainKeepsInstalledWhenOffline(t *testing.T) {
	t.Setenv(TagEnv, "")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, TagName), []byte("v312.0.1\n"), 0o644)
	offline := &Client{BaseURL: "http://127.0.0.1:" + freePort(t), CacheTTL: -1, Timeout: 2 * time.Second}
	tag, note, err := Choose(context.Background(), offline, dir)
	if err != nil || tag != "v312.0.1" || !strings.Contains(note, "keeping v312.0.1") {
		t.Errorf("%q %q %v", tag, note, err)
	}
	_ = os.Remove(filepath.Join(dir, TagName))
	if _, _, err := Choose(context.Background(), offline, dir); err == nil || !strings.Contains(err.Error(), "Cannot list") {
		t.Errorf("%v", err)
	}
	// Another tag was asked for: keeping the installed one would be wrong.
	_ = os.WriteFile(filepath.Join(dir, TagName), []byte("v312.0.1\n"), 0o644)
	t.Setenv(TagEnv, "v313.0.0")
	if _, _, err := Choose(context.Background(), offline, dir); err == nil {
		t.Error("kept the installed tag against CHEMOTION_API_TAG")
	}
}

func TestChooseIsDefault(t *testing.T) {
	t.Setenv(TagEnv, "")
	g := newGithub(t)
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, TagName), []byte("v312.0.1\n"), 0o644)
	if tag, note, err := Choose(context.Background(), g.client(), dir); err != nil || tag != "v312.0.1" || note != "" {
		t.Errorf("%q %q %v", tag, note, err)
	}
	_ = os.Remove(filepath.Join(dir, TagName)) // a fresh install: the newest
	if tag, _, err := Choose(context.Background(), g.client(), dir); err != nil || tag != "v1000.0.0" {
		t.Errorf("%q %v", tag, err)
	}
}

var tags = []string{"v401.1.1", "v401.0.0", "v312.1.1", "v312.1.0", "v312.0.1", "v1234.0.0", "v311.0.2"}

const about = "<h4>Version: v4.0.1</h4>\n<h4>Base revision: 0debdbef54</h4>\n<h4>Current revision: 84f58f4207e0dd09019478f5dfbb24be36916061</h4>"

func TestMapping(t *testing.T) {
	for got, want := range map[string]string{LineOf("v312.1.1"): "312", LineOf("version-3"): "", ELNOf("v401.1.1"): "4.0.1", ELNOf("v1234.0.0"): ""} {
		if got != want {
			t.Errorf("%q != %q", got, want)
		}
	}
	if key, err := ParseELNKey("3.1.2"); err != nil || key != (ELNKey{3, 1, 2}) {
		t.Error(key, err)
	}
	for _, bad := range []string{"3.1", "a.b.c", ""} {
		if _, err := ParseELNKey(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestELNVersionsNewestFirstWithoutDuplicates(t *testing.T) {
	if got := ELNVersions(tags); !reflect.DeepEqual(got, []string{"4.0.1", "3.1.2", "3.1.1"}) {
		t.Errorf("%v", got)
	}
	if got := ELNVersions([]string{"v1234.0.0"}); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestReleaseFor(t *testing.T) {
	check := func(eln string, list []string, want Release) {
		t.Helper()
		if got, err := ReleaseFor(eln, list); err != nil || got != want {
			t.Errorf("%s: %+v %v", eln, got, err)
		}
	}
	check("3.1.2", tags, Release{"v312.1.1", "3.1.2", true})
	check("v4.0.1 (abc)", tags, Release{"v401.1.1", "4.0.1", true})
	check("3.1.5", tags, Release{"v312.1.1", "3.1.2", false})
	check("9.9.9", tags, Release{"v401.1.1", "4.0.1", false})
	if got, _ := ReleaseFor("3.1.2", []string{"v312.0.9", "v312.0.10"}); got.Tag != "v312.0.10" {
		t.Error(got)
	}
	if _, err := ReleaseFor("3.0.0", tags); err == nil || !strings.Contains(err.Error(), "older") {
		t.Errorf("%v", err)
	}
	if _, err := ReleaseFor("three", tags); err == nil {
		t.Error("accepted")
	}
}

func TestSortOrder(t *testing.T) {
	list := []string{"v312.0.9", "v312.0.10", "v312.0.1rc1", "v312.0.1", "v312.1"}
	SortNewestFirst(list)
	if want := []string{"v312.1", "v312.0.10", "v312.0.9", "v312.0.1rc1", "v312.0.1"}; !reflect.DeepEqual(list, want) {
		t.Errorf("%v", list)
	}
}

func TestParseELNVersion(t *testing.T) {
	for page, want := range map[string]string{about: "4.0.1", "<h4>Version: 3.1.2</h4>": "3.1.2", "<h4>Base revision: abc</h4>": ""} {
		if got := ParseELNVersion(page); got != want {
			t.Errorf("%q", got)
		}
	}
}

func TestServerELNVersion(t *testing.T) {
	var page atomic.Value
	var status atomic.Int32
	page.Store(about)
	status.Store(200)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/about" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte(page.Load().(string)))
	}))
	defer server.Close()
	ctx := context.Background()
	for _, url := range []string{server.URL, server.URL + "/"} {
		if got, err := ServerELNVersion(ctx, url, true); err != nil || got != "4.0.1" {
			t.Errorf("%q %v", got, err)
		}
	}
	page.Store("<h4>no version here</h4>")
	if _, err := ServerELNVersion(ctx, server.URL, true); err == nil || !strings.Contains(err.Error(), "no version") {
		t.Errorf("%v", err)
	}
	status.Store(404)
	if _, err := ServerELNVersion(ctx, server.URL, true); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Errorf("%v", err)
	}
}

func TestServerELNVersionTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(about)) }))
	defer server.Close()
	if _, err := ServerELNVersion(context.Background(), server.URL, true); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Errorf("a self-signed certificate was accepted: %v", err)
	}
	if got, err := ServerELNVersion(context.Background(), server.URL, false); err != nil || got != "4.0.1" {
		t.Errorf("%q %v", got, err)
	}
}

func TestServerELNVersionUnreachable(t *testing.T) {
	_, err := ServerELNVersion(context.Background(), "http://127.0.0.1:"+freePort(t), true)
	if err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Errorf("%v", err)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	return port
}

func TestCheckInstalledWithTags(t *testing.T) {
	check := func(eln string, list []string, installed string) string {
		return CheckInstalled(eln, list, installed, SettingsAdvice)
	}
	if check("3.1.2", tags, "v312.0.1") != "" { // same line
		t.Error("same line")
	}
	text := check("4.0.1", tags, "v312.1.0")
	for _, part := range []string{"ELN 4.0.1", "v312.1.0 (for ELN 3.1.2)", "Install v401.1.1 (Settings → Chemotion)."} {
		if !strings.Contains(text, part) {
			t.Errorf("%q missing in %q", part, text)
		}
	}
	if check("3.1.5", tags, "v312.1.1") != "" { // nearest lower line
		t.Error("nearest lower line")
	}
	if !strings.Contains(check("3.1.5", tags, "v401.0.0"), "v312.1.1") {
		t.Error("v401 for 3.1.5")
	}
	if check("2.0.0", tags, "v312.1.1") != "" || check("4.0.1", tags, "") != "" || check("garbage", tags, "v312.1.1") != "" {
		t.Error("cannot be judged")
	}
	if check("4.0.1", []string{}, "v312.1.1") != "" { // known to be empty: cannot be judged
		t.Error("empty list")
	}
	if check("4.0.1", tags, "branch x") != "" {
		t.Error("branch")
	}
}

func TestCheckInstalledOffline(t *testing.T) {
	check := func(eln, installed string) string { return CheckInstalled(eln, nil, installed, SettingsAdvice) }
	if check("3.1.2", "v312.0.1") != "" || check("3.1.5", "v312.0.1") != "" { // may be the nearest lower line
		t.Error("fits")
	}
	text := check("3.1.2", "v401.1.1") // newer than the server
	if !strings.Contains(text, "ELN 3.1.2") || !strings.Contains(text, "v401.1.1") || strings.Contains(text, "Install v") {
		t.Errorf("%q", text)
	}
	if check("4.0.1", "v312.1.1") == "" { // other major version
		t.Error("other major")
	}
	if check("4.0.1", "") != "" {
		t.Error("nothing installed")
	}
	if got := CheckInstalled("3.1.2", nil, "v401.1.1", " (pip install x)"); !strings.HasSuffix(got, "version (pip install x).") {
		t.Errorf("%q", got)
	}
}

// Not ported: test_install_a_tag, test_install_a_branch,
// test_install_failure_and_timeout (install() runs setup_workspace.sh, i.e.
// bash/pip/git; the Go app installs releases itself in a later milestone) and
// the stdin checks of test_choose_is_default (the installers' script mode).
