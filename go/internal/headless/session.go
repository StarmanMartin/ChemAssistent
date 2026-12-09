package headless

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

// session is what `start` sets up: the config, the release, the folders and the shared checker.
type session struct {
	cfg         config.Config
	tag         string
	workspace   string
	exchangeDir string
	skillsDir   string
	// jupyter: offer execute_jupyter (start's `jupyter`, T20); the code always runs in a kernel.
	jupyter bool
	// tempExchange: exchangeDir is a temporary folder the program made without `jupyter` (nobody
	// learns its path, so it is removed again at shutdown).
	tempExchange bool
	deps         *Deps

	mu      sync.Mutex // guards checker and codeRun
	checker Checker
	codeRun *codeRunner

	catMu     sync.Mutex // guards the catalog fields (listed once per session)
	catDone   bool
	catSrc    chemmcp.Source
	catTools  []chemmcp.Tool
	catErr    error     // the last failed listing
	catFailed time.Time // when it failed: no new attempt before catalogRetry
}

// catalogRetry is how long a failed listing is remembered: new_conversation blocks the request loop
// while it lists (up to catalogLimit), so a broken catalog must not cost that on every conversation.
var catalogRetry = 5 * time.Minute

// catalog is the release's MCP catalog (source and all tools), listed once per session; nil tools
// when the release has none. The source is the shared catalog kernel: never closed per conversation.
// A failed listing is answered from memory for catalogRetry, then tried again.
func (se *session) catalog(ctx context.Context) (chemmcp.Source, []chemmcp.Tool, error) {
	se.catMu.Lock()
	defer se.catMu.Unlock()
	if se.catDone {
		return se.catSrc, se.catTools, nil
	}
	if se.catErr != nil && time.Since(se.catFailed) < catalogRetry {
		return nil, nil, se.catErr
	}
	if !chemmcp.Available(se.workspace) {
		se.catDone = true
		return nil, nil, nil
	}
	if se.catSrc == nil {
		se.catSrc = se.deps.NewCatalog(se.cfg, se.tag)
	}
	lctx, cancel := context.WithTimeout(ctx, catalogLimit)
	defer cancel()
	tools, err := chemmcp.Tools(lctx, se.workspace, apiversions.InstalledTag(se.workspace), se.catSrc)
	if err != nil {
		se.catErr, se.catFailed = err, time.Now()
		return nil, nil, err
	}
	se.catDone, se.catTools, se.catErr = true, tools, nil
	return se.catSrc, tools, nil
}

// realRunner is executor.Executor as a Runner.
type realRunner struct{ *executor.Executor }

func (r realRunner) NotebookURL() string { return r.Executor.Bridge().NotebookURL() }

// RemoveFolder deletes the conversation's folder on the JupyterLab server.
func (r realRunner) RemoveFolder(ctx context.Context) error {
	b := r.Executor.Bridge()
	return b.Client.Delete(ctx, b.Folder())
}

func withDefaults(d Deps) Deps {
	if d.LoadSaved == nil {
		d.LoadSaved = loadSaved
	}
	if d.ServerELN == nil {
		d.ServerELN = apiversions.ServerELNVersion
	}
	if d.Install == nil {
		d.Install = settingsform.Install
	}
	if d.NewRunner == nil {
		d.NewRunner = func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error) {
			ex, err := executor.New(cfg, info, opts)
			if err != nil {
				return nil, err
			}
			return realRunner{ex}, nil
		}
	}
	if d.NewChecker == nil {
		d.NewChecker = func(cfg config.Config) Checker {
			return executor.NewChecker(jupyter.NewClient(jupyter.OptionsFrom(cfg)), cfg.JupyterFolder)
		}
	}
	if d.NewCatalog == nil {
		d.NewCatalog = func(cfg config.Config, tag string) chemmcp.Source {
			return executor.NewCatalog(jupyter.NewClient(jupyter.OptionsFrom(cfg)), cfg.JupyterFolder,
				kernel.Options{Tag: tag, RestartWait: time.Duration(cfg.RestartWait) * time.Second}).Source()
		}
	}
	if d.SkillsDir == "" {
		d.SkillsDir = settingsform.SkillsDir()
	}
	return d
}

// loadSaved is the desktop app's saved settings (config.json and the keyring). An unreadable keyring
// leaves its secrets empty; CHEMOTION_PASSWORD and KI_TOOLBOX_API_KEY may stand in (headless.py).
func loadSaved() (config.Config, *config.Map, error) {
	raw := config.ReadRawConfig(config.Options{})
	if raw.KeyringProblem != "" {
		var missing []string
		if os.Getenv(config.PasswordEnv) == "" && raw.Str("password") == "" && raw.Str("chemotion_token") == "" {
			missing = append(missing, "the Chemotion API token or password (or set CHEMOTION_PASSWORD)")
		}
		if config.AgentOf(raw.Map) == "api" && config.AIToken(raw.Map) == "" {
			missing = append(missing, "the AI token (or set "+config.AITokenEnv+")")
		}
		if len(missing) > 0 {
			return config.Config{}, nil, &config.ValueError{Msg: fmt.Sprintf(
				"The saved settings keep %s in the system keyring, which cannot be read here: %s. "+
					"Alternatively pass a config.", strings.Join(missing, " and "), raw.KeyringProblem)}
		}
	}
	cfg, err := config.LoadConfig(config.Options{KeyringOptional: true})
	return cfg, raw.Map, err
}

// startParams are the parameters of `start`.
type startParams struct {
	Config       json.RawMessage `json:"config"`
	ReportBugs   bool            `json:"report_bugs"`
	Jupyter      bool            `json:"jupyter"`
	ExchangeDir  *string         `json:"exchange_dir"`
	APITag       *string         `json:"api_tag"`
	Workspace    *string         `json:"workspace"`
	CheckVersion bool            `json:"check_version"`
	// CheckOnly: only choose the release and judge it against the server (chemassistent's
	// version_warning()); no JupyterLab, AI settings, install or session are needed or made.
	CheckOnly bool `json:"check_only"`
}

func (s *Server) start(ctx context.Context, raw json.RawMessage) (any, *failure) {
	s.mu.Lock()
	started := s.sess != nil
	s.mu.Unlock()
	if started {
		return nil, fail(KindProtocol, "start was already called")
	}
	p := startParams{CheckVersion: true}
	if f := decode(raw, &p); f != nil {
		return nil, f
	}
	cfg, data, f := s.loadConfig(p.Config)
	if f != nil {
		return nil, f
	}
	workspace := s.deps.Workspace
	explicitWorkspace := p.Workspace != nil && *p.Workspace != ""
	if explicitWorkspace {
		workspace = *p.Workspace
	}
	if workspace == "" {
		workspace = DefaultWorkspace()
	}
	workspace, _ = filepath.Abs(workspace)
	if p.CheckOnly {
		p.CheckVersion = true
		tag, warning, f := s.chooseRelease(ctx, cfg, p, workspace)
		if f != nil {
			return nil, f
		}
		return map[string]any{"version": s.deps.Version, "release": tag, "version_warning": warning}, nil
	}
	// Public issues only when the caller asks (the evals); a script must not read the desktop's
	// saved conversations.
	cfg.DeveloperMode, cfg.HistoryAccess = p.ReportBugs, false
	if cfg.Agent != "api" && cfg.Agent != "ollama" {
		return nil, fail(KindConfig, "The headless interface supports OpenAI-compatible API and Ollama agents only")
	}
	if problem := config.AIProblem(data); problem != "" {
		return nil, fail(KindConfig, problem)
	}
	if !cfg.Jupyter() {
		text := executor.JupyterRequired
		if problem := config.JupyterProblem(data); problem != "" {
			text = problem + " " + text
		}
		return nil, fail(KindJupyter, text)
	}

	exchangeDir, tempExchange := "", false
	if p.ExchangeDir != nil {
		exchangeDir = *p.ExchangeDir
	}
	if exchangeDir == "" {
		dir, err := os.MkdirTemp("", "chemassistent-")
		if err != nil {
			return nil, fail(KindInternal, err.Error())
		}
		// With `jupyter` the folder is the caller's (Conversation.exchange); without, nobody sees it.
		exchangeDir, tempExchange = dir, !p.Jupyter
	} else if abs, err := filepath.Abs(exchangeDir); err == nil {
		exchangeDir = abs
	}
	if err := os.MkdirAll(exchangeDir, 0o755); err != nil {
		return nil, fail(KindConfig, "The exchange folder cannot be made: "+err.Error())
	}
	ready := false
	defer func() {
		if !ready && tempExchange {
			_ = os.RemoveAll(exchangeDir)
		}
	}()

	tag, warning, f := s.chooseRelease(ctx, cfg, p, workspace)
	if f != nil {
		return nil, f
	}
	// A hand-made workspace the caller names (CHEMOTION_API.md without our tag file) is used as it is.
	handMade := explicitWorkspace && prompts.ReferenceReady(workspace) && apiversions.InstalledTag(workspace) == ""
	if !handMade && !kernel.WorkspaceReady(workspace, tag) {
		s.w.event("status", map[string]any{"text": fmt.Sprintf("Installing chemotion_api %s on JupyterLab and building its reference...", tag)})
		ok, text := s.deps.Install(ctx, settingsform.InstallOptions{Config: cfg, Tag: tag, Workspace: workspace,
			Progress: func(t string) { s.w.event("status", map[string]any{"text": t}) }})
		if !ok {
			return nil, fail(KindJupyter, text)
		}
	}
	if !prompts.ReferenceReady(workspace) {
		return nil, fail(KindConfig, fmt.Sprintf("%s is missing in the workspace %s", prompts.Reference, workspace))
	}

	sess := &session{cfg: cfg, tag: tag, workspace: workspace, exchangeDir: exchangeDir, skillsDir: s.deps.SkillsDir,
		deps: &s.deps, jupyter: p.Jupyter, tempExchange: tempExchange}
	s.mu.Lock()
	s.sess = sess
	s.mu.Unlock()
	ready = true
	return map[string]any{"version": s.deps.Version, "release": tag, "version_warning": warning,
		"chemotion_tools": s.chemotionTools(ctx, cfg, workspace, tag)}, nil
}

// catalogLimit bounds start's listing of the MCP catalog.
const catalogLimit = 3 * time.Minute

// chemotionTools is start's `chemotion_tools`: the counts of the release's MCP catalog
// ({available, minimum, extended}), or nil when the release has none or it cannot be listed (the
// agent then works from the skill as before; the problem goes to the log).
func (s *Server) chemotionTools(ctx context.Context, cfg config.Config, workspace, tag string) any {
	if !chemmcp.Available(workspace) {
		return nil
	}
	// The catalog kernel is not closed: its notebook (chemotion-tools.ipynb) is shared by every
	// program on this JupyterLab, so closing it could kill another program's listing or render. It
	// is only started on a cache miss (once per release) and a dead one is replaced on the next call.
	src := s.deps.NewCatalog(cfg, tag)
	// The counts are only information: a slow or hanging catalog kernel must not hold `start` up
	// (headless.py gives it START_TIMEOUT_S in all).
	lctx, cancel := context.WithTimeout(ctx, catalogLimit)
	defer cancel()
	tools, err := chemmcp.Tools(lctx, workspace, apiversions.InstalledTag(workspace), src)
	if err != nil {
		s.log.Warn("chemotion_api MCP catalog", "error", err)
		return nil
	}
	minimum, extended := chemmcp.Counts(tools)
	return map[string]any{"available": true, "minimum": minimum, "extended": extended}
}

// loadConfig is the config object of `start`, or the saved config when it is null.
func (s *Server) loadConfig(raw json.RawMessage) (config.Config, *config.Map, *failure) {
	if len(strings.TrimSpace(string(raw))) == 0 || strings.TrimSpace(string(raw)) == "null" {
		cfg, data, err := s.deps.LoadSaved()
		if err != nil {
			return config.Config{}, nil, fail(KindConfig, err.Error())
		}
		return cfg, data, nil
	}
	given, err := config.ParseMap(raw)
	if err != nil {
		return config.Config{}, nil, fail(KindConfig, "config must be a JSON object: "+err.Error())
	}
	data := config.Example()
	for _, key := range given.Keys() {
		data.Set(key, given.Value(key))
	}
	cfg, err := config.ConfigFromMap(data)
	if err != nil {
		return config.Config{}, nil, fail(KindConfig, err.Error())
	}
	return cfg, data, nil
}

// pipAdvice ends the hint of a version warning when the caller forced a release.
const pipAdvice = " (leave api_tag unset: the release is then chosen from the server's ELN version)"

// chooseRelease is T22: api_tag, else the release of the server's ELN line; where the server cannot be
// asked it is the release the workspace has. The warning is "" when the release fits the server.
func (s *Server) chooseRelease(ctx context.Context, cfg config.Config, p startParams, workspace string) (tag, warning string, f *failure) {
	installed := apiversions.InstalledTag(workspace)
	eln, elnErr := "", error(nil)
	if p.APITag == nil || *p.APITag == "" || p.CheckVersion {
		eln, elnErr = s.deps.ServerELN(ctx, cfg.URL, cfg.VerifyTLS)
	}
	var tags []string
	var tagsErr error
	if eln != "" {
		tags, tagsErr = s.listTags(ctx, cfg)
	}
	if p.APITag != nil && *p.APITag != "" {
		tag = *p.APITag
		if !apiversions.Usable(tag) {
			return "", "", fail(KindConfig, fmt.Sprintf("api_tag %q is no chemotionapi version (they start with v and three digits).", tag))
		}
		if p.CheckVersion && eln != "" && tagsErr == nil {
			warning = apiversions.CheckInstalled(eln, tags, tag, pipAdvice)
		}
		return tag, warning, nil
	}
	switch {
	case elnErr == nil && tagsErr == nil:
		release, err := apiversions.ReleaseFor(eln, tags)
		if err != nil {
			return "", "", fail(KindConfig, err.Error())
		}
		if !release.Exact && p.CheckVersion {
			warning = fmt.Sprintf("Your Chemotion runs ELN %s, but chemotionapi has no release for it; %s (for ELN %s) is used, so the assistant's code may fail.",
				apiversions.CleanELNVersion(eln), release.Tag, release.ELN)
		}
		return release.Tag, warning, nil
	case installed != "":
		why := elnErr
		if why == nil {
			why = tagsErr
		}
		s.w.event("warning", map[string]any{"text": fmt.Sprintf("The release could not be chosen from the server (%v); the installed %s is used.", why, installed)})
		if p.CheckVersion && eln != "" {
			// The release list is unknown (offline): CheckInstalled still judges the line (tags nil).
			warning = apiversions.CheckInstalled(eln, nil, installed, pipAdvice)
		}
		return installed, warning, nil
	}
	why := elnErr
	if why == nil {
		why = tagsErr
	}
	return "", "", fail(KindConfig, fmt.Sprintf("No chemotionapi release could be chosen: %v. Pass api_tag (for example v401.1.1).", why))
}

func (s *Server) listTags(ctx context.Context, cfg config.Config) ([]string, error) {
	if s.deps.ListTags != nil {
		return s.deps.ListTags(ctx, cfg)
	}
	s.mu.Lock()
	if s.tags == nil {
		s.tags = &apiversions.Client{Token: cfg.GithubToken}
	}
	client := s.tags
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return client.ListTags(ctx)
}

// sharedChecker is the one read-only checker of the process (made on the first approval).
func (se *session) sharedChecker() Checker {
	se.mu.Lock()
	defer se.mu.Unlock()
	if se.checker == nil {
		se.checker = se.deps.NewChecker(se.cfg)
	}
	return se.checker
}

func (se *session) close(ctx context.Context, log *slog.Logger) {
	se.mu.Lock()
	checker, code := se.checker, se.codeRun
	se.checker, se.codeRun = nil, nil
	se.mu.Unlock()
	if code != nil {
		code.close(ctx, log)
	}
	if checker != nil {
		if err := checker.Close(ctx); err != nil {
			log.Warn("closing the read-only checker", "error", err)
		}
	}
	if se.tempExchange {
		if err := os.RemoveAll(se.exchangeDir); err != nil {
			log.Warn("removing the temporary exchange folder", "error", err)
		}
	}
}

// DefaultWorkspace is headless's own workspace: CHEMASSISTENT_WORKSPACE when set, else
// <state>/headless-workspace — never the desktop app's workspace next to the binary, which `start`
// would otherwise reinstall for another release (an api_tag, another ELN) under the running app.
func DefaultWorkspace() string {
	if dir := os.Getenv("CHEMASSISTENT_WORKSPACE"); dir != "" {
		return dir
	}
	return filepath.Join(paths.StateDir(), "headless-workspace")
}
