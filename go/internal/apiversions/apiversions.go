// Package apiversions knows the chemotionapi versions the workspace can be set
// up with (port of api_versions.py, standard library only).
//
// A version is a release tag of the chemotionapi repository that starts with
// "v" and at least three digits (v312.1.1); other tags (0.3.32, ...) are older
// releases the app does not support. A tag vXYZ.a.b belongs to the release line
// XYZ, made for the Chemotion ELN X.Y.Z (v312.1.1 -> ELN 3.1.2): users pick the
// ELN version (or it is read from the server's /about page) and ReleaseFor
// finds the release. The installed tag/branch is recorded by the installer in
// <workspace>/chemotionapi.tag / chemotionapi.branch.
//
// Differences from Python: the tags and branches come from the GitHub REST API
// (no git binary); install() (runs setup_workspace.sh) and the installers'
// script mode are not ported (the Go app installs releases itself, later).
package apiversions

import (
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Repository constants (api_versions.REPO_URL names the same repository).
const (
	Repo       = "Chemotion/chemotionapi"
	RepoURL    = "https://github.com/" + Repo + ".git"
	APIBase    = "https://api.github.com"
	TagName    = "chemotionapi.tag"
	BranchName = "chemotionapi.branch"
	TagEnv     = "CHEMOTION_API_TAG"
	// SettingsAdvice ends the install hint of CheckInstalled in the app.
	SettingsAdvice = " (Settings → Chemotion)"
)

var tagPattern = regexp.MustCompile(`^v\d{3,}`)

// VersionError is an error with a message meant for the user.
type VersionError struct{ Msg string }

func (e *VersionError) Error() string { return e.Msg }

func versionErr(format string, args ...any) error {
	return &VersionError{fmt.Sprintf(format, args...)}
}

// Usable is true for a tag that starts with "v" and at least three digits.
func Usable(tag string) bool { return tagPattern.MatchString(tag) }

// digitRuns are the numbers of a tag as digit strings (no leading zeros).
func digitRuns(tag string) []string {
	runs := regexp.MustCompile(`\d+`).FindAllString(tag, -1)
	for i, run := range runs {
		if trimmed := strings.TrimLeft(run, "0"); trimmed != "" {
			runs[i] = trimmed
		} else {
			runs[i] = "0"
		}
	}
	return runs
}

func compareDigits(a, b string) int {
	if len(a) != len(b) {
		if len(a) < len(b) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// CompareTags orders tags like version_key(): by their numbers (v312.0.10
// after v312.0.9), the text breaks ties. Negative: a < b.
func CompareTags(a, b string) int {
	ra, rb := digitRuns(a), digitRuns(b)
	for i := 0; i < len(ra) && i < len(rb); i++ {
		if c := compareDigits(ra[i], rb[i]); c != 0 {
			return c
		}
	}
	if len(ra) != len(rb) {
		if len(ra) < len(rb) {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}

// SortNewestFirst sorts tags newest first, in place.
func SortNewestFirst(tags []string) {
	sort.SliceStable(tags, func(i, j int) bool { return CompareTags(tags[i], tags[j]) > 0 })
}

// --- listing through the GitHub API --------------------------------------------------

// Client reads the repository's tags and branches from the GitHub REST API,
// unauthenticated unless Token is set. The API allows 60 requests per hour per
// IP address without a token (5000 with one); one listing costs 1 request for
// the tags (100 per page) and 1 for the branches. The client therefore keeps
// the answers in memory for CacheTTL and asks again with If-None-Match (a
// 304 answer does not count against the limit); callers should keep one Client
// for the process and not list on every keystroke.
type Client struct {
	HTTP    *http.Client  // nil: http.DefaultClient
	BaseURL string        // "" = APIBase (tests: an httptest server)
	Repo    string        // "" = Repo
	Token   string        // optional GitHub token (the settings' github_token)
	Timeout time.Duration // per listing; 0 = 60 s
	// CacheTTL is how long an answer is reused without asking: 0 = 10 minutes,
	// negative = never (always ask, still with the ETag).
	CacheTTL time.Duration

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	names []string
	etag  string
	when  time.Time
}

func (c *Client) ttl() time.Duration {
	switch {
	case c.CacheTTL == 0:
		return 10 * time.Minute
	case c.CacheTTL < 0:
		return 0
	}
	return c.CacheTTL
}

func (c *Client) repo() string {
	if c.Repo != "" {
		return c.Repo
	}
	return Repo
}

func (c *Client) baseURL() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return APIBase
}

var nextLink = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="next"`)

// names lists the "name" of every element of an endpoint, following the Link
// header's "next" pages.
func (c *Client) names(ctx context.Context, endpoint string) ([]string, error) {
	pageURL := fmt.Sprintf("%s/repos/%s/%s?per_page=100", c.baseURL(), c.repo(), endpoint)
	c.mu.Lock()
	known, have := c.cache[pageURL]
	c.mu.Unlock()
	if have && time.Since(known.when) < c.ttl() {
		return append([]string(nil), known.names...), nil
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}

	var result []string
	etag := ""
	for page, next := 0, pageURL; next != ""; page++ {
		if page >= 50 {
			return nil, versionErr("%s lists too many %s", c.repo(), endpoint)
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, versionErr("%s is not a usable address (%v)", next, err)
		}
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		request.Header.Set("User-Agent", "ChemAssistent")
		if c.Token != "" {
			request.Header.Set("Authorization", "Bearer "+c.Token)
		}
		if page == 0 && have && known.etag != "" {
			request.Header.Set("If-None-Match", known.etag)
		}
		response, err := client.Do(request)
		if err != nil {
			if ctx.Err() == context.DeadlineExceeded {
				return nil, versionErr("%s did not answer within %.0f s", c.baseURL(), timeout.Seconds())
			}
			return nil, versionErr("%s is not reachable (%s)", c.baseURL(), reason(err))
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
		_ = response.Body.Close()
		if readErr != nil {
			return nil, versionErr("%s is not reachable (%s)", c.baseURL(), reason(readErr))
		}
		if response.StatusCode == http.StatusNotModified && page == 0 && have {
			known.when = time.Now()
			c.store(pageURL, known)
			return append([]string(nil), known.names...), nil
		}
		if response.StatusCode != http.StatusOK {
			return nil, rateOrStatus(response, body, c.Token != "")
		}
		if page == 0 {
			etag = response.Header.Get("ETag")
		}
		found, err := parseNames(body)
		if err != nil {
			return nil, versionErr("GitHub's answer for %s could not be read (%v)", endpoint, err)
		}
		result = append(result, found...)
		next = ""
		if match := nextLink.FindStringSubmatch(response.Header.Get("Link")); match != nil {
			next = match[1]
		}
	}
	c.store(pageURL, cached{names: result, etag: etag, when: time.Now()})
	return append([]string(nil), result...), nil
}

func (c *Client) store(key string, value cached) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[key] = value
}

func reason(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	return err.Error()
}

// rateOrStatus is the message of a non-200 answer; GitHub says "rate limit"
// with 403 or 429 and X-RateLimit-Remaining: 0.
func rateOrStatus(response *http.Response, body []byte, haveToken bool) error {
	limited := response.StatusCode == http.StatusTooManyRequests ||
		(response.StatusCode == http.StatusForbidden && response.Header.Get("X-RateLimit-Remaining") == "0")
	if limited {
		text := "GitHub's rate limit for listing the chemotionapi versions is used up"
		if reset, err := strconv.ParseInt(response.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			text += " (resets at " + time.Unix(reset, 0).Format("15:04") + ")"
		}
		if !haveToken {
			text += "; a GitHub token in the settings raises it"
		}
		return &VersionError{text + "."}
	}
	message := strings.TrimSpace(string(body))
	if found := regexp.MustCompile(`"message"\s*:\s*"([^"]*)"`).FindStringSubmatch(message); found != nil {
		message = found[1]
	}
	if message == "" || len(message) > 200 {
		return versionErr("GitHub answered HTTP %d", response.StatusCode)
	}
	return versionErr("GitHub answered HTTP %d (%s)", response.StatusCode, message)
}

// ListRefs gives the usable tags of the repository, newest first, and its
// branches sorted by name.
func (c *Client) ListRefs(ctx context.Context) (tags, branches []string, err error) {
	all, err := c.names(ctx, "tags")
	if err != nil {
		return nil, nil, err
	}
	for _, tag := range all {
		if Usable(tag) {
			tags = append(tags, tag)
		}
	}
	SortNewestFirst(tags)
	if branches, err = c.names(ctx, "branches"); err != nil {
		return nil, nil, err
	}
	sort.Strings(branches)
	return tags, branches, nil
}

// ListTags gives the usable tags, newest first (one request).
func (c *Client) ListTags(ctx context.Context) ([]string, error) {
	all, err := c.names(ctx, "tags")
	if err != nil {
		return nil, err
	}
	var tags []string
	for _, tag := range all {
		if Usable(tag) {
			tags = append(tags, tag)
		}
	}
	SortNewestFirst(tags)
	return tags, nil
}

// --- what is installed ----------------------------------------------------------------

// InstalledTag is the tag the installer recorded in the workspace, or "".
func InstalledTag(workspace string) string {
	raw, err := os.ReadFile(filepath.Join(workspace, TagName))
	if err != nil {
		return ""
	}
	if tag := strings.TrimSpace(string(raw)); Usable(tag) {
		return tag
	}
	return ""
}

// InstalledBranch is the branch installed instead of a tag, or "".
func InstalledBranch(workspace string) string {
	raw, err := os.ReadFile(filepath.Join(workspace, BranchName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// InstalledLabel is what is installed: "v312.0.1", "branch version-3" or "".
func InstalledLabel(workspace string) string {
	if branch := InstalledBranch(workspace); branch != "" {
		return "branch " + branch
	}
	return InstalledTag(workspace)
}

// DefaultTag is $CHEMOTION_API_TAG if set, else the installed tag if it is
// still released, else the newest. `tags` is newest first and not empty.
func DefaultTag(tags []string, current string) (string, error) {
	if wanted := strings.TrimSpace(os.Getenv(TagEnv)); wanted != "" {
		if !contains(tags, wanted) {
			return "", versionErr("%s=%s is not a released version (%s)", TagEnv, wanted, strings.Join(tags, ", "))
		}
		return wanted, nil
	}
	if contains(tags, current) {
		return current, nil
	}
	if len(tags) == 0 {
		return "", versionErr("There is no released chemotionapi version")
	}
	return tags[0], nil
}

// Choose is what the installers' `default <workspace>` printed: the tag to
// install for the workspace. It never asks. When the releases cannot be listed
// the installed tag is kept (note says so) as long as nothing else was asked for.
func Choose(ctx context.Context, client *Client, workspace string) (tag, note string, err error) {
	current := InstalledTag(workspace)
	tags, listErr := client.ListTags(ctx)
	if listErr == nil && len(tags) == 0 {
		listErr = versionErr("%s has no tag that starts with v and three digits", RepoURL)
	}
	if listErr != nil {
		if current == "" {
			return "", "", versionErr("Cannot list the chemotionapi versions: %v", listErr)
		}
		if wanted := os.Getenv(TagEnv); wanted != "" && wanted != current {
			return "", "", versionErr("Cannot list the chemotionapi versions: %v", listErr)
		}
		return current, fmt.Sprintf("Cannot list the chemotionapi versions (%v); keeping %s.", listErr, current), nil
	}
	tag, err = DefaultTag(tags, current)
	return tag, "", err
}

// --- release lines and ELN versions ---------------------------------------------------------

// Release is the answer of ReleaseFor.
type Release struct {
	Tag   string // the release to install
	ELN   string // the ELN version of its line
	Exact bool   // false: the line of a lower ELN version
}

// ELNKey is an ELN version "X.Y.Z" as numbers.
type ELNKey [3]int

func (k ELNKey) less(o ELNKey) bool {
	for i := range k {
		if k[i] != o[i] {
			return k[i] < o[i]
		}
	}
	return false
}

var (
	linePattern = regexp.MustCompile(`^v(\d{3,})`)
	elnPattern  = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// LineOf is the release line of a tag: "v312.1.1" -> "312"; "" when unusable.
func LineOf(tag string) string {
	if match := linePattern.FindStringSubmatch(strings.TrimSpace(tag)); match != nil {
		return match[1]
	}
	return ""
}

// ELNOf is the ELN version a tag is made for: "v312.1.1" -> "3.1.2"; "" when
// the line is not three digits.
func ELNOf(tag string) string {
	line := LineOf(tag)
	if len(line) != 3 {
		return ""
	}
	return string(line[0]) + "." + string(line[1]) + "." + string(line[2])
}

// ParseELNKey reads "3.1.2"; an error unless it is X.Y.Z of digits.
func ParseELNKey(version string) (ELNKey, error) {
	version = strings.TrimSpace(version)
	var key ELNKey
	if !elnPattern.MatchString(version) {
		return key, fmt.Errorf("not an ELN version: %q", version)
	}
	for i, part := range strings.Split(version, ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			return key, fmt.Errorf("not an ELN version: %q", version)
		}
		key[i] = number
	}
	return key, nil
}

// ELNVersions are the ELN versions that have a release line, newest first.
func ELNVersions(tags []string) []string {
	found := map[ELNKey]string{}
	for _, tag := range tags {
		if eln := ELNOf(tag); eln != "" {
			key, _ := ParseELNKey(eln)
			found[key] = eln
		}
	}
	keys := make([]ELNKey, 0, len(found))
	for key := range found {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[j].less(keys[i]) })
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		result = append(result, found[key])
	}
	return result
}

// CleanELNVersion: "v4.0.1 (abc)" -> "4.0.1".
func CleanELNVersion(version string) string {
	words := strings.Fields(version)
	if len(words) == 0 {
		return ""
	}
	return strings.TrimPrefix(words[0], "v")
}

// ReleaseFor is the highest release of the line of `elnVersion`; without such
// a line the highest of the nearest lower line (Exact false).
func ReleaseFor(elnVersion string, tags []string) (Release, error) {
	version := CleanELNVersion(elnVersion)
	wanted, err := ParseELNKey(version)
	if err != nil {
		return Release{}, versionErr("“%s” is not an ELN version like 4.0.1", elnVersion)
	}
	lines := map[ELNKey]string{}
	for _, tag := range tags {
		eln := ELNOf(tag)
		if eln == "" {
			continue
		}
		key, _ := ParseELNKey(eln)
		if best, ok := lines[key]; !ok || CompareTags(tag, best) > 0 {
			lines[key] = tag
		}
	}
	if tag, ok := lines[wanted]; ok {
		return Release{tag, version, true}, nil
	}
	var best ELNKey
	found := false
	for key := range lines {
		if key.less(wanted) && (!found || best.less(key)) {
			best, found = key, true
		}
	}
	if !found {
		return Release{}, versionErr("No chemotionapi release for ELN %s or an older ELN version", version)
	}
	tag := lines[best]
	return Release{tag, ELNOf(tag), false}, nil
}

var aboutVersion = regexp.MustCompile(`Version:\s*v?(\d+(?:\.\d+)*)`)

// ParseELNVersion reads the ELN version from its /about page
// ("Version: v4.0.1" -> "4.0.1"), or "".
func ParseELNVersion(page string) string {
	if match := aboutVersion.FindStringSubmatch(page); match != nil {
		return match[1]
	}
	return ""
}

// ServerTimeout is how long ServerELNVersion waits for the ELN.
const ServerTimeout = 10 * time.Second

// ServerELNVersion is the ELN version of the server at `serverURL`, read from
// its public /about page; a *VersionError with a short reason otherwise.
func ServerELNVersion(ctx context.Context, serverURL string, verifyTLS bool) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, ServerTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(serverURL, "/")+"/about", nil)
	if err != nil {
		return "", versionErr("%s is not reachable (%s)", serverURL, reason(err))
	}
	request.Header.Set("User-Agent", "ChemAssistent")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !verifyTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user switched verification off
	}
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return "", versionErr("%s is not reachable (%s)", serverURL, reason(err))
	}
	defer response.Body.Close()
	if response.StatusCode >= 400 {
		return "", versionErr("/about answered HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 500_000))
	if err != nil {
		return "", versionErr("%s is not reachable (%s)", serverURL, reason(err))
	}
	version := ParseELNVersion(string(body))
	if version == "" {
		return "", versionErr("/about names no version")
	}
	return version, nil
}

// CheckInstalled is a warning when the installed release does not fit the
// server's ELN version, else "" (also when it cannot be judged: nothing or a
// branch installed, a version that is no X.Y.Z). `tags == nil` means the
// releases are not known (offline); a non-nil empty list is "no releases".
// `advice` ends the install hint (SettingsAdvice; headless the pip command).
func CheckInstalled(elnVersion string, tags []string, installed, advice string) string {
	if installed == "" || LineOf(installed) == "" {
		return ""
	}
	version := CleanELNVersion(elnVersion)
	wanted, err := ParseELNKey(version)
	if err != nil {
		return ""
	}
	installedELN := ELNOf(installed)
	described := installed
	if installedELN != "" {
		described = fmt.Sprintf("%s (for ELN %s)", installed, installedELN)
	}
	if tags != nil {
		expected, err := ReleaseFor(version, tags)
		if err != nil {
			return ""
		}
		if LineOf(installed) == LineOf(expected.Tag) {
			return ""
		}
		return fmt.Sprintf("Your Chemotion runs ELN %s, but chemotionapi %s is installed, "+
			"so the assistant's code may fail. Install %s%s.", version, described, expected.Tag, advice)
	}
	if installedELN == "" {
		return ""
	}
	have, _ := ParseELNKey(installedELN)
	if have == wanted || (have.less(wanted) && have[0] == wanted[0]) {
		return "" // the same line, or possibly the nearest lower one
	}
	return fmt.Sprintf("Your Chemotion runs ELN %s, but chemotionapi %s is installed, "+
		"so the assistant's code may fail. Install a release for ELN %s or the "+
		"nearest lower ELN version%s.", version, described, version, advice)
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// parseNames reads the names out of a GitHub list answer ([{"name": …}, …]).
func parseNames(body []byte) ([]string, error) {
	var items []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(items))
	for _, item := range items {
		if item.Name != "" {
			names = append(names, item.Name)
		}
	}
	return names, nil
}
