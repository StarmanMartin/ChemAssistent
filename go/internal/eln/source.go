package eln

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Options configure a Source. Every field has a default; tests replace them.
type Options struct {
	// LoadConfig reads the settings for every request (a fresh read, so
	// changes apply at once). Default: config.LoadConfig with the keyring.
	LoadConfig func() (config.Config, error)
	// SaveSetting saves one non-secret key (the Types menu's choice).
	// Default: config.SaveSetting.
	SaveSetting func(key string, value any) error
	// Installed names the chemotionapi release the kernel has ("v401.1.1",
	// "branch x", "") for the version message of a failed request. Default:
	// apiversions.InstalledLabel of the workspace; "" = no version check.
	Installed func() string
	// VersionCheck returns the warning and the release to install when the
	// server's ELN version does not fit `installed`. Default: ServerELNVersion
	// + the GitHub tag list of apiversions.
	VersionCheck func(ctx context.Context, cfg config.Config, installed string) (warning, release string)
	// Releases lists the chemotionapi releases for the default VersionCheck
	// (nil: GitHub, with the settings' github_token).
	Releases *apiversions.Client
	// RequestTimeout (default 120 s) and DownloadTimeout (600 s) limit one request.
	RequestTimeout  time.Duration
	DownloadTimeout time.Duration
	// RetryBackoff is the wait before a repeated read (default 1 s, times the attempt).
	RetryBackoff time.Duration
	// MaxPreviewBytes limits a preview image (default MaxPreviewBytes).
	MaxPreviewBytes int
}

// Source is ExplorerSource: the Explorer's and Details panel's data. It logs in
// on the first request with fresh credentials (the config is read for every
// request), again after a 401 and when URL, user, password, API token or the
// TLS setting changed. Requests may run concurrently.
type Source struct {
	opt Options
	api *apiversions.Client

	mu     sync.Mutex
	cfg    config.Config
	haveCf bool
	cur    *session
	checks map[checkKey]checkResult

	// loginMu serializes logins; mu is never held over network I/O, so
	// SaveTypes, Close and the bookkeeping of other requests never wait for one.
	loginMu sync.Mutex
	// apiMu guards api (its Token and the tag listing) for concurrent version checks.
	apiMu sync.Mutex

	previewMu sync.Mutex
	previews  map[int64]int64
}

type loginKey struct {
	url, user, password, token string
	verifyTLS                  bool
}

type checkKey struct{ url, installed string }
type checkResult struct{ warning, release string }

// session is one login: its client, line and the classes loaded with it.
type session struct {
	key loginKey
	cli *Client

	mu      sync.Mutex
	classes map[string]Class
	names   []string
}

// NewSource creates a Source with the given options.
func NewSource(opt Options) *Source {
	if opt.LoadConfig == nil {
		opt.LoadConfig = func() (config.Config, error) { return config.LoadConfig(config.Options{}) }
	}
	if opt.SaveSetting == nil {
		opt.SaveSetting = config.SaveSetting
	}
	if opt.Installed == nil {
		opt.Installed = func() string { return apiversions.InstalledLabel(paths.WorkspaceDir()) }
	}
	if opt.RequestTimeout <= 0 {
		opt.RequestTimeout = RequestSeconds * time.Second
	}
	if opt.DownloadTimeout <= 0 {
		opt.DownloadTimeout = DownloadSeconds * time.Second
	}
	if opt.RetryBackoff <= 0 {
		opt.RetryBackoff = time.Second
	}
	if opt.MaxPreviewBytes <= 0 {
		opt.MaxPreviewBytes = MaxPreviewBytes
	}
	api := opt.Releases
	if api == nil {
		api = &apiversions.Client{}
	}
	s := &Source{opt: opt, api: api, checks: map[checkKey]checkResult{}, previews: map[int64]int64{}}
	if s.opt.VersionCheck == nil {
		s.opt.VersionCheck = s.defaultVersionCheck
	}
	return s
}

// Close forgets the session (the next request logs in again).
func (s *Source) Close() {
	s.mu.Lock()
	s.cur = nil
	s.mu.Unlock()
}

// -- login ------------------------------------------------------------------------

// login returns the current session, logging in when there is none, the
// credentials changed, or `stale` (the session that just got a 401) is still the
// current one.
func (s *Source) login(ctx context.Context, stale *session) (*session, config.Config, error) {
	cfg, err := s.opt.LoadConfig()
	if err != nil {
		return nil, cfg, &Error{Msg: fmt.Sprintf("%s (%s)", NotConfigured, err)}
	}
	key := loginKey{cfg.URL, cfg.User, cfg.Password, cfg.ChemotionToken, cfg.VerifyTLS}
	current := func() *session {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cur != nil && s.cur.key == key && s.cur != stale {
			return s.cur
		}
		return nil
	}
	s.mu.Lock()
	s.cfg, s.haveCf = cfg, true
	s.mu.Unlock()
	if sess := current(); sess != nil {
		return sess, cfg, nil
	}
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	if sess := current(); sess != nil { // another request logged in meanwhile
		return sess, cfg, nil
	}
	s.mu.Lock()
	s.cur = nil
	s.mu.Unlock()
	cli := NewClient(cfg.URL, cfg.VerifyTLS)
	cli.Backoff = s.opt.RetryBackoff
	err = cli.Ping(ctx)
	if err == nil {
		err = cli.DetectLine(ctx)
	}
	if err == nil {
		err = cli.Authenticate(ctx, cfg.User, cfg.Password, cfg.ChemotionToken)
	}
	if err != nil {
		var refused *unauthorizedError
		switch {
		case errors.As(err, &refused):
			return nil, cfg, &Error{Msg: LoginFailed}
		case ctx.Err() != nil:
			return nil, cfg, err
		}
		return nil, cfg, &Error{Msg: fmt.Sprintf("Cannot connect to Chemotion at %s: %v", cfg.URL, err)}
	}
	sess := &session{key: key, cli: cli}
	s.mu.Lock()
	s.cur = sess
	s.mu.Unlock()
	return sess, cfg, nil
}

// call runs `work` with a logged-in session, once more after a fresh login
// when the session expired. Failures become *Error with a message for the user
// (or the context's error when the caller cancelled).
func call[T any](s *Source, ctx context.Context, timeout time.Duration, work func(ctx context.Context, sess *session, cfg config.Config) (T, error)) (T, error) {
	var zero T
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fail := func(err error) (T, error) { return zero, s.explain(ctx, callCtx, timeout, err) }

	sess, cfg, err := s.login(callCtx, nil)
	if err != nil {
		return fail(err)
	}
	result, err := work(callCtx, sess, cfg)
	if err == nil {
		s.succeeded()
		return result, nil
	}
	var ex *Error
	if errors.As(err, &ex) || callCtx.Err() != nil || !IsUnauthorized(err) {
		return fail(err)
	}
	sess, cfg, err = s.login(callCtx, sess)
	if err != nil {
		return fail(err)
	}
	result, err = work(callCtx, sess, cfg)
	if err != nil {
		return fail(err)
	}
	s.succeeded()
	return result, nil
}

// explain turns err into what the user sees: *Error as it is; the caller's
// cancellation as the context error; a timeout and any other error as a text;
// and the version message when the installed release does not fit the server.
func (s *Source) explain(parent, callCtx context.Context, timeout time.Duration, err error) error {
	var ex *Error
	var big *ImageTooLargeError
	switch {
	case errors.As(err, &ex):
	case errors.As(err, &big) || errors.Is(err, ErrUnsupportedImage):
		return err // the caller tells them apart
	case parent.Err() != nil:
		return parent.Err()
	case callCtx.Err() != nil:
		ex = errf("Chemotion did not answer within %g s.", timeout.Seconds())
	default:
		ex = errf("Chemotion answered with an error: %v", err)
	}
	return s.versionMessage(parent, ex)
}

func (s *Source) succeeded() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.haveCf {
		return
	}
	delete(s.checks, checkKey{s.cfg.URL, s.opt.Installed()})
}

// versionMessage is ExplorerProxy._explained: `ex`, or the warning when the
// installed release does not fit the server (checked once per URL and release;
// a login error is not checked).
func (s *Source) versionMessage(ctx context.Context, ex *Error) error {
	s.mu.Lock()
	cfg, ok := s.cfg, s.haveCf
	s.mu.Unlock()
	installed := s.opt.Installed()
	if ex.Msg == LoginFailed || strings.HasPrefix(ex.Msg, NotConfigured) || !ok || installed == "" {
		return ex
	}
	key := checkKey{cfg.URL, installed}
	s.mu.Lock()
	result, seen := s.checks[key]
	s.mu.Unlock()
	if !seen {
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		result.warning, result.release = s.opt.VersionCheck(checkCtx, cfg, installed)
		cancel()
		s.mu.Lock()
		s.checks[key] = result
		s.mu.Unlock()
	}
	if result.warning != "" {
		return &Error{Msg: result.warning, Release: result.release}
	}
	return ex
}

func (s *Source) defaultVersionCheck(ctx context.Context, cfg config.Config, installed string) (string, string) {
	version, err := apiversions.ServerELNVersion(ctx, cfg.URL, cfg.VerifyTLS)
	if err != nil {
		return "", ""
	}
	tagCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s.apiMu.Lock()
	defer s.apiMu.Unlock()
	if s.opt.Releases == nil {
		s.api.Token = cfg.GithubToken
	}
	tags, err := s.api.ListTags(tagCtx)
	if err != nil {
		tags = nil // offline: the warning without a release
	}
	text := apiversions.CheckInstalled(version, tags, installed, apiversions.SettingsAdvice)
	if text == "" {
		return "", ""
	}
	release := ""
	if tags != nil {
		if r, err := apiversions.ReleaseFor(version, tags); err == nil {
			release = r.Tag
		}
	}
	return text, release
}

// -- classes ------------------------------------------------------------------------

func (sess *session) allClasses(ctx context.Context) (map[string]Class, []string, error) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.classes == nil {
		classes, names, err := sess.cli.loadClasses(ctx)
		if err != nil {
			return nil, nil, err
		}
		sess.classes, sess.names = classes, names
	}
	return sess.classes, sess.names, nil
}

func (sess *session) dropClasses() {
	sess.mu.Lock()
	sess.classes, sess.names = nil, nil
	sess.mu.Unlock()
}

// -- what the tab asks for ------------------------------------------------------------

// Collections is the tree: "All", the own collections, then "Shared with me"
// (only when something is shared).
func (s *Source) Collections(ctx context.Context) ([]*Node, error) {
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) ([]*Node, error) {
		sess.dropClasses() // the tree is loaded afresh, so are the types
		return sess.cli.Collections(ctx)
	})
}

// Types lists the ELN's types in its order ("place"), then the generic ones by
// label; inactive ones left out. Shown: chosen in the config (explorer_types),
// else DefaultTypes. A built-in "sample" the server omits is added.
func (s *Source) Types(ctx context.Context) ([]TypeInfo, error) {
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, cfg config.Config) ([]TypeInfo, error) {
		classes, names, err := sess.allClasses(ctx)
		if err != nil {
			return nil, err
		}
		return typeList(classes, names, cfg.ExplorerTypes), nil
	})
}

// SaveTypes saves the choice: `shown` of the `known` types of this server;
// saved names of types this server does not have stay as they were.
func (s *Source) SaveTypes(shown, known []string) error {
	s.mu.Lock()
	chosen := s.cfg.ExplorerTypes
	s.mu.Unlock()
	current := chosen
	if chosen == nil {
		current = DefaultTypes
	}
	value := append([]string{}, shown...)
	for _, name := range current {
		if !contains(known, name) {
			value = append(value, name)
		}
	}
	if err := s.opt.SaveSetting("explorer_types", value); err != nil {
		return errf("The choice of types was not saved: %v", err)
	}
	s.mu.Lock()
	s.cfg.ExplorerTypes = append([]string{}, value...)
	s.mu.Unlock()
	return nil
}

func contains(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}

// Row is one element of a listing (the Explorer's describe() data of an element row).
type Row struct {
	ID         int64  `json:"id"`
	Type       string `json:"type"`
	ShortLabel string `json:"short_label"`
	Name       string `json:"name"`
	UpdatedAt  string `json:"updated_at"`
	URL        string `json:"url"`
	Tooltip    string `json:"tooltip"`
}

// PageResult is one page of one type in one collection.
type PageResult struct {
	Items []Row `json:"items"`
	Total int   `json:"total"`
	More  bool  `json:"more"`
	Page  int   `json:"page"`
}

// Page lists one page of one type in one collection. A collection without an
// id ("Shared with me") gives an empty page.
func (s *Source) Page(ctx context.Context, collection Collection, typeName string, page, perPage int) (*PageResult, error) {
	if perPage <= 0 {
		perPage = PerPage
	}
	if page < 1 {
		page = 1
	}
	if collection.ID == nil {
		return &PageResult{Items: []Row{}, Page: page}, nil
	}
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (*PageResult, error) {
		classes, _, err := sess.allClasses(ctx)
		if err != nil {
			return nil, err
		}
		klass, ok := classes[typeName]
		if !ok {
			return nil, errf("This Chemotion has no element type '%s'.", typeName)
		}
		return sess.cli.listPage(ctx, klass, typeLabel(typeName, classes), collection, page, perPage)
	})
}

// -- details --------------------------------------------------------------------------

// DetailsRaw loads one element's raw JSON, as the line's getter does
// (GET <route>/<id>.json); a generic type (LabIMotion) comes with its class.
// A type with neither a built-in route on this ELN line nor a generic class on
// the server gives Raw.Unsupported. The URL needs the collection the element is
// shown in ("" gives no URL).
func (s *Source) DetailsRaw(ctx context.Context, typeName string, id int64, collectionID string) (*Raw, error) {
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (*Raw, error) {
		classes, _, err := sess.allClasses(ctx)
		if err != nil {
			return nil, err
		}
		return sess.cli.element(ctx, classes, typeName, id, collectionID)
	})
}

// RememberPreviews records which attachment is the preview of which analysis
// (what the details model says); Preview("analysis", id) needs it, because the
// ELN has no route to ask a container for it.
func (s *Source) RememberPreviews(analysisToAttachment map[int64]int64) {
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	if len(s.previews) > 5000 {
		s.previews = map[int64]int64{}
	}
	for analysis, attachment := range analysisToAttachment {
		s.previews[analysis] = attachment
	}
}

// ImageRefNames are the names of the images in notes: IMAGE_NAMES in element_views.
var ImageRefNames = map[string]string{"sample": "structure", "reaction": "scheme"}

// Image loads one image by its server path (an SVG as text, a PNG, JPEG or GIF
// as base64). Errors: *ImageTooLargeError (more than MaxImageBytes, Name "element"),
// ErrUnsupportedImage, an *HTTPError for a status other than 200 (401 logs in
// again), or the usual *Error.
func (s *Source) Image(ctx context.Context, path string) (Image, error) {
	return call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (Image, error) {
		return sess.cli.image(ctx, path)
	})
}

// LoadImages is ExplorerSource._load_images: GET every image `refs` names
// (key -> server path). An image that is missing, too large or fails to load
// is left out with a note (the details are shown without it); the keys are
// loaded in alphabetical order. A 401 logs in again.
func (s *Source) LoadImages(ctx context.Context, typeName string, refs map[string]string) (map[string]Image, []string, error) {
	result, err := call(s, ctx, s.opt.RequestTimeout, func(ctx context.Context, sess *session, _ config.Config) (loadedImages, error) {
		return loadImages(ctx, sess, typeName, refs)
	})
	return result.images, result.notes, err
}

type loadedImages struct {
	images map[string]Image
	notes  []string
}

func loadImages(ctx context.Context, sess *session, typeName string, refs map[string]string) (loadedImages, error) {
	out := loadedImages{images: map[string]Image{}}
	for _, key := range sortedKeys(refs) {
		name := key
		if key == "image" || key == "scheme" {
			name = ImageRefNames[typeName]
		}
		if name == "" {
			name = "element"
		}
		image, err := sess.cli.image(ctx, refs[key])
		if err != nil {
			var big *ImageTooLargeError
			switch {
			case errors.As(err, &big):
				out.notes = append(out.notes, ImageTooLargeText(name))
			case IsUnauthorized(err) || ctx.Err() != nil:
				return loadedImages{}, err
			default:
				log.Printf("eln: image %s not loaded: %v", refs[key], err)
				out.notes = append(out.notes, fmt.Sprintf("The %s image could not be loaded.", name))
			}
			continue
		}
		out.images[key] = image
	}
	return out, nil
}
