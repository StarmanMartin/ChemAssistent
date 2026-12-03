package kernel

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// TarballURL is where a release tag's archive comes from (%s = the tag).
const TarballURL = "https://github.com/" + apiversions.Repo + "/archive/refs/tags/%s.tar.gz"

// Limits of what is taken from a release archive.
const (
	maxArchiveBytes = 300 << 20 // the compressed download
	maxFileBytes    = 20 << 20
	maxTotalBytes   = 100 << 20
	downloadTimeout = 3 * time.Minute
)

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// WorkspaceOptions say which release goes into which workspace folder.
type WorkspaceOptions struct {
	// Dir is the workspace folder (paths.WorkspaceDir()).
	Dir string
	// Tag is the chemotion_api release (apiversions.Usable).
	Tag string
	// Reference builds CHEMOTION_API.md from the release's docs ("docs/<name>.rst"
	// -> text); in the app it is Runtime.APIReference (the docstrings come
	// from the kernel's chemotion_api).
	Reference func(ctx context.Context, docs map[string]string) (string, error)
	// HTTP downloads the archive; nil = a client with a timeout.
	HTTP *http.Client
	// URL is the archive's URL; "" = TarballURL for Tag. Tests point it at httptest.
	URL string
	// Force fetches again although the workspace has this tag already.
	Force bool
}

// WorkspaceInfo says what ProvisionWorkspace did.
type WorkspaceInfo struct {
	Tag string
	// Commit is the release's commit (from the archive), "" if unknown.
	Commit string
	// Cached: the workspace had this release already; nothing was downloaded.
	Cached bool
	// Skills counts the skill folders (chemotionapi/skills/*/SKILL.md).
	Skills int
}

// WorkspaceReady is true when the workspace holds the release the way
// ProvisionWorkspace leaves it (setup_workspace.sh's result for a tag).
func WorkspaceReady(dir, tag string) bool {
	if apiversions.InstalledTag(dir) != tag || apiversions.InstalledBranch(dir) != "" {
		return false
	}
	if info, err := os.Stat(filepath.Join(dir, "CHEMOTION_API.md")); err != nil || info.Size() == 0 {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "chemotionapi", "skills"))
	return err == nil && info.IsDir()
}

// ProvisionWorkspace puts a chemotionapi release into the workspace, like
// setup_workspace.sh but without git and pip: the tag's archive from GitHub
// gives chemotionapi/skills/ and chemotionapi/docs/ (what the agent reads),
// CHEMOTION_API.md comes from opts.Reference, and chemotionapi.tag is written
// last, so an interrupted run is simply repeated. The installed chemotion_api
// package is the kernel's business (Runtime.Provision). A workspace that has
// the tag already (also one from the Python app's git checkout) is left alone.
func ProvisionWorkspace(ctx context.Context, opts WorkspaceOptions) (WorkspaceInfo, error) {
	tag := opts.Tag
	if !apiversions.Usable(tag) || !tagPattern.MatchString(tag) {
		return WorkspaceInfo{}, fmt.Errorf("%q is no chemotionapi version (they start with v and three digits).", tag)
	}
	if opts.Dir == "" || opts.Reference == nil {
		return WorkspaceInfo{}, fmt.Errorf("ProvisionWorkspace needs a folder and a Reference function")
	}
	if !opts.Force && WorkspaceReady(opts.Dir, tag) {
		return WorkspaceInfo{Tag: tag, Cached: true, Skills: countSkills(opts.Dir)}, nil
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return WorkspaceInfo{}, err
	}
	stage, err := os.MkdirTemp(opts.Dir, ".chemotionapi-")
	if err != nil {
		return WorkspaceInfo{}, err
	}
	defer os.RemoveAll(stage)
	commit, docs, err := fetchRelease(ctx, opts, filepath.Join(stage, "chemotionapi"))
	if err != nil {
		return WorkspaceInfo{}, err
	}
	reference, err := opts.Reference(ctx, docs)
	if err != nil {
		return WorkspaceInfo{}, err
	}
	if commit != "" { // lessons.APICommit reads <workspace>/chemotionapi/.git/HEAD
		git := filepath.Join(stage, "chemotionapi", ".git")
		if err := os.MkdirAll(git, 0o755); err != nil {
			return WorkspaceInfo{}, err
		}
		if err := os.WriteFile(filepath.Join(git, "HEAD"), []byte(commit+"\n"), 0o644); err != nil {
			return WorkspaceInfo{}, err
		}
	}
	// The old tag goes first: an interrupted run must not leave the new files under the old tag
	// (WorkspaceReady would then take them for the old release).
	if err := os.Remove(filepath.Join(opts.Dir, apiversions.TagName)); err != nil && !os.IsNotExist(err) {
		return WorkspaceInfo{}, err
	}
	target := filepath.Join(opts.Dir, "chemotionapi")
	if err := os.RemoveAll(target); err != nil {
		return WorkspaceInfo{}, err
	}
	if err := os.Rename(filepath.Join(stage, "chemotionapi"), target); err != nil {
		return WorkspaceInfo{}, err
	}
	if err := writeAtomic(filepath.Join(opts.Dir, "CHEMOTION_API.md"), reference); err != nil {
		return WorkspaceInfo{}, err
	}
	_ = os.Remove(filepath.Join(opts.Dir, apiversions.BranchName))
	if err := writeAtomic(filepath.Join(opts.Dir, apiversions.TagName), tag+"\n"); err != nil {
		return WorkspaceInfo{}, err
	}
	return WorkspaceInfo{Tag: tag, Commit: commit, Skills: countSkills(opts.Dir)}, nil
}

func countSkills(dir string) int {
	matches, _ := filepath.Glob(filepath.Join(dir, "chemotionapi", "skills", "*", "SKILL.md"))
	return len(matches)
}

func writeAtomic(file, text string) error {
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := paths.Replace(tmp, file); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// fetchRelease downloads the archive and writes its skills/ and docs/ into
// dest; it returns the commit and the reST files of docs/.
func fetchRelease(ctx context.Context, opts WorkspaceOptions, dest string) (string, map[string]string, error) {
	url := opts.URL
	if url == "" {
		url = fmt.Sprintf(TarballURL, opts.Tag)
	}
	client := opts.HTTP
	if client == nil {
		client = &http.Client{Timeout: downloadTimeout}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("Could not download chemotionapi %s: %v", opts.Tag, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("GitHub answered HTTP %d for chemotionapi %s", resp.StatusCode, opts.Tag)
	}
	gz, err := gzip.NewReader(io.LimitReader(resp.Body, maxArchiveBytes))
	if err != nil {
		return "", nil, fmt.Errorf("The archive of chemotionapi %s is no gzip file: %v", opts.Tag, err)
	}
	var (
		commit string
		docs   = map[string]string{}
		total  int64
	)
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", nil, fmt.Errorf("Reading the archive of chemotionapi %s failed: %v", opts.Tag, err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			if c := h.PAXRecords["comment"]; commitPattern.MatchString(c) {
				commit = c
			}
			continue
		}
		if h.Typeflag != tar.TypeReg {
			continue // directories are made as needed; links are never followed
		}
		// "chemotionapi-402.0.1/skills/x/SKILL.md" -> "skills/x/SKILL.md"
		i := strings.IndexByte(h.Name, '/')
		if i < 0 {
			continue
		}
		rel := path.Clean(h.Name[i+1:])
		if !(strings.HasPrefix(rel, "skills/") || strings.HasPrefix(rel, "docs/")) || !filepath.IsLocal(rel) {
			continue
		}
		if h.Size > maxFileBytes || total+h.Size > maxTotalBytes {
			return "", nil, fmt.Errorf("The archive of chemotionapi %s is larger than expected", opts.Tag)
		}
		total += h.Size
		data, err := io.ReadAll(io.LimitReader(tr, maxFileBytes+1))
		if err != nil {
			return "", nil, fmt.Errorf("Reading the archive of chemotionapi %s failed: %v", opts.Tag, err)
		}
		file := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return "", nil, err
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			return "", nil, err
		}
		if strings.HasPrefix(rel, "docs/") && strings.HasSuffix(rel, ".rst") {
			docs[rel] = string(data)
		}
	}
	if len(docs) == 0 || docs["docs/index.rst"] == "" {
		return "", nil, fmt.Errorf("The archive of chemotionapi %s has no docs/index.rst", opts.Tag)
	}
	if _, err := os.Stat(filepath.Join(dest, "skills")); err != nil {
		return "", nil, fmt.Errorf("The archive of chemotionapi %s has no skills/ folder", opts.Tag)
	}
	return commit, docs, nil
}
