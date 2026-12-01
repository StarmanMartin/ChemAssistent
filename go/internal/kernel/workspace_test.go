package kernel

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

type entry struct {
	name, body string
	typ        byte
}

// archive builds a GitHub-style tag archive: a pax global header with the commit, then files.
func archive(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header",
		PAXRecords: map[string]string{"comment": sha}}); err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Typeflag: typ, Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Linkname: "/etc/passwd"}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func goodArchive(t *testing.T) []byte {
	return archive(t,
		entry{name: "chemotionapi-402.0.1/", typ: tar.TypeDir},
		entry{name: "chemotionapi-402.0.1/skills/chemotion/SKILL.md", body: "---\nname: chemotion\ndescription: d\n---\n"},
		entry{name: "chemotionapi-402.0.1/skills/chemotion/references/api.md", body: "api"},
		entry{name: "chemotionapi-402.0.1/docs/index.rst", body: "Index\n=====\n"},
		entry{name: "chemotionapi-402.0.1/docs/usage.rst", body: "Usage\n=====\n"},
		entry{name: "chemotionapi-402.0.1/docs/logo.png", body: "PNG"},
		entry{name: "chemotionapi-402.0.1/README.md", body: "ignored"},
		entry{name: "chemotionapi-402.0.1/chemotion_api/x.py", body: "ignored"},
		entry{name: "chemotionapi-402.0.1/skills/link", typ: tar.TypeSymlink},
		entry{name: "chemotionapi-402.0.1/skills/../../escape.txt", body: "evil"},
		entry{name: "chemotionapi-402.0.1/docs/../../../escape2.rst", body: "evil"},
	)
}

func server(t *testing.T, body []byte, status int, hits *int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			*hits++
		}
		if status != 200 {
			http.Error(w, "nope", status)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func reference(docs *map[string]string, err error) func(context.Context, map[string]string) (string, error) {
	return func(_ context.Context, d map[string]string) (string, error) {
		if docs != nil {
			*docs = d
		}
		if err != nil {
			return "", err
		}
		return "# chemotion_api reference (tag v402.0.1)\n", nil
	}
}

func TestProvisionWorkspace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")
	hits := 0
	srv := server(t, goodArchive(t), 200, &hits)
	var docs map[string]string
	opts := WorkspaceOptions{Dir: dir, Tag: tag, URL: srv.URL + "/x.tar.gz", Reference: reference(&docs, nil)}
	info, err := ProvisionWorkspace(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if info.Tag != tag || info.Commit != sha || info.Cached || info.Skills != 1 {
		t.Fatalf("%+v", info)
	}
	for _, f := range []string{"chemotionapi/skills/chemotion/SKILL.md", "chemotionapi/skills/chemotion/references/api.md",
		"chemotionapi/docs/index.rst", "chemotionapi/docs/logo.png", "CHEMOTION_API.md"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	for _, f := range []string{"chemotionapi/README.md", "chemotionapi/chemotion_api", "chemotionapi/skills/link"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s should not be there", f)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape.txt")); err == nil {
		t.Fatal("path traversal")
	}
	if len(docs) != 2 || docs["docs/index.rst"] != "Index\n=====\n" || docs["docs/usage.rst"] == "" {
		t.Fatalf("docs given to the reference builder: %v", docs)
	}
	// what the other packages read
	if got := apiversions.InstalledTag(dir); got != tag {
		t.Fatalf("tag file: %q", got)
	}
	if got := lessons.APICommit(dir); got != sha[:7] {
		t.Fatalf("commit: %q", got)
	}
	md, _ := os.ReadFile(filepath.Join(dir, "CHEMOTION_API.md"))
	if !strings.HasPrefix(string(md), "# chemotion_api reference") {
		t.Fatalf("%q", md)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") || strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("left over: %s", e.Name())
		}
	}
	// the second call is cached: no download
	info, err = ProvisionWorkspace(context.Background(), opts)
	if err != nil || !info.Cached || hits != 1 || info.Skills != 1 {
		t.Fatalf("%+v %v hits %d", info, err, hits)
	}
	opts.Force = true
	if info, err = ProvisionWorkspace(context.Background(), opts); err != nil || info.Cached || hits != 2 {
		t.Fatalf("%+v %v hits %d", info, err, hits)
	}
}

func TestProvisionWorkspaceReplacesAnotherRelease(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "chemotionapi", "skills", "old"), 0o755)
	os.WriteFile(filepath.Join(dir, "chemotionapi", "old.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, "chemotionapi.tag"), []byte("v312.1.1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chemotionapi.branch"), []byte("version-3\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "CHEMOTION_API.md"), []byte("old"), 0o644)
	srv := server(t, goodArchive(t), 200, nil)
	if _, err := ProvisionWorkspace(context.Background(), WorkspaceOptions{Dir: dir, Tag: tag, URL: srv.URL, Reference: reference(nil, nil)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "chemotionapi", "old.txt")); err == nil {
		t.Fatal("the old checkout stayed")
	}
	if apiversions.InstalledBranch(dir) != "" || apiversions.InstalledTag(dir) != tag {
		t.Fatal("tag/branch files")
	}
}

func TestProvisionWorkspaceFailuresKeepTheOldOne(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "chemotionapi", "skills"), 0o755)
	os.WriteFile(filepath.Join(dir, "chemotionapi.tag"), []byte("v312.1.1\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "CHEMOTION_API.md"), []byte("old"), 0o644)
	ctx := context.Background()
	cases := map[string]WorkspaceOptions{
		"http":      {URL: server(t, nil, 404, nil).URL, Reference: reference(nil, nil)},
		"not gzip":  {URL: server(t, []byte("hello"), 200, nil).URL, Reference: reference(nil, nil)},
		"reference": {URL: server(t, goodArchive(t), 200, nil).URL, Reference: reference(nil, errors.New("kernel down"))},
		"no docs":   {URL: server(t, archive(t, entry{name: "r/skills/a/SKILL.md", body: "x"}), 200, nil).URL, Reference: reference(nil, nil)},
		"no skills": {URL: server(t, archive(t, entry{name: "r/docs/index.rst", body: "x"}), 200, nil).URL, Reference: reference(nil, nil)},
	}
	for name, o := range cases {
		o.Dir, o.Tag = dir, tag
		if _, err := ProvisionWorkspace(ctx, o); err == nil {
			t.Errorf("%s: no error", name)
		}
		if got := apiversions.InstalledTag(dir); got != "v312.1.1" {
			t.Errorf("%s: tag file changed to %q", name, got)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "CHEMOTION_API.md")); string(b) != "old" {
			t.Errorf("%s: reference changed", name)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 3 {
			t.Errorf("%s: left over in the workspace: %v", name, entries)
		}
	}
	if _, err := ProvisionWorkspace(ctx, WorkspaceOptions{Dir: dir, Tag: "0.3.32", Reference: reference(nil, nil)}); err == nil ||
		!strings.Contains(err.Error(), "is no chemotionapi version") {
		t.Fatal(err)
	}
}

func TestWorkspaceReady(t *testing.T) {
	dir := t.TempDir()
	if WorkspaceReady(dir, tag) {
		t.Fatal("empty")
	}
	// a Python-made workspace: git checkout, tag file, reference
	os.MkdirAll(filepath.Join(dir, "chemotionapi", "skills"), 0o755)
	os.WriteFile(filepath.Join(dir, "chemotionapi.tag"), []byte(tag+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "CHEMOTION_API.md"), []byte("x"), 0o644)
	if !WorkspaceReady(dir, tag) || WorkspaceReady(dir, "v401.1.1") {
		t.Fatal("ready check")
	}
	os.WriteFile(filepath.Join(dir, "chemotionapi.branch"), []byte("main\n"), 0o644)
	if WorkspaceReady(dir, tag) {
		t.Fatal("a branch install is not a tag install")
	}
}
