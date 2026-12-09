package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/chemmcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/mcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// Constants of app.py.
const (
	// RecentConversations is how many the prompt lists.
	RecentConversations = 6
	// MaxModelErrorChars cuts the error under the model list and the job problems in the menu.
	MaxModelErrorChars = 120
	// AttachmentsOnlyText is the first message when only attachments were given.
	AttachmentsOnlyText = "Have a look at the attachments."
	// SettingsHint ends every problem shown in the prompt.
	SettingsHint = "\nOpen the settings with the gear button."
	// ReferenceMissing is _ready_config's text when the Chemotion API reference is missing. Python names
	// install.sh; Go's workspace comes from the settings (Chemotion version), see the report.
	ReferenceMissing = "The Chemotion API reference is missing in %s. Choose the Chemotion version in the settings (Chemotion tab) to install it."
	// CLIAgentText is the problem while the command-line agents are not built into the program
	// (Deps.NewCLIAgent is nil).
	CLIAgentText = "The command-line agents (Claude Code, Codex) are not available in this version yet."
	// CannotReadText is shown when a saved conversation is gone or broken.
	CannotReadText = "This conversation cannot be read any more."
)

// VersionNoteRetry and VersionNoteTries: the version warning waits for a running turn to end.
var (
	VersionNoteRetry = time.Second
	VersionNoteTries = 120
)

// ProblemError is a problem to show in the prompt (config incomplete, API reference missing, ...);
// Error() is the whole text including "Open the settings with the gear button.".
type ProblemError struct{ Text string }

func (e *ProblemError) Error() string { return e.Text }

// Runner is the executor of one conversation (*executor.Executor; fakes in tests).
type Runner interface {
	// Run runs a decided request (it never fails: a failure is a Result).
	Run(ctx context.Context, req executor.Request) executor.Result
	// ReadOnly is the "readonly" auto-run check (an error means "do not auto-run").
	ReadOnly(ctx context.Context, code string) (bool, string, error)
	// CloseChemotion shuts down the Chemotion kernel (the notebook's kernel stays for a resumed conversation).
	CloseChemotion(ctx context.Context) error
}

var _ Runner = (*executor.Executor)(nil)

// Deps are what the App uses from the outside; zero fields get the real thing. Tests replace them.
type Deps struct {
	// LoadConfig reads the validated settings (default config.LoadConfig(LoadOptions)); it is called per
	// conversation and per run (fresh credentials).
	LoadConfig func() (config.Config, error)
	// RawConfig reads the raw settings for the problem checks (default config.ReadRawConfig(LoadOptions)).
	RawConfig func() *config.RawConfig
	// LoadOptions are the options of the default LoadConfig/RawConfig (the UI thread sets MainThread).
	LoadOptions config.Options
	// NewRunner makes a conversation's executor (default executor.New).
	NewRunner func(cfg config.Config, info executor.ConversationInfo, opts executor.Options) (Runner, error)
	// NewChecker makes the one read-only checker (default executor.NewChecker on a client of cfg).
	NewChecker func(cfg config.Config) Checker
	// NewCatalog makes the one catalog kernel for the release tag (default executor.NewCatalog on a
	// client of cfg).
	NewCatalog func(cfg config.Config, tag string) CatalogHandle
	// ModelInfos lists the endpoint's models (default agent.ModelInfos).
	ModelInfos func(ctx context.Context, url, token string) (map[string]agent.ModelInfo, error)
	// ServerVersion reads the ELN's version (default apiversions.ServerELNVersion).
	ServerVersion func(ctx context.Context, url string, verifyTLS bool) (string, error)
	// ListTags lists the chemotionapi releases (default one apiversions.Client for the process).
	ListTags func(ctx context.Context) ([]string, error)
	// InstalledTag is the installed chemotionapi release (default apiversions.InstalledTag(Workspace)).
	InstalledTag func() string
	// Workspace is the assistant's workspace (default paths.WorkspaceDir()), SkillsDir the app's own
	// skills folder ("" = none).
	Workspace, SkillsDir string
	// Jobs is the registry (default jobs.New with jupyter.NewProvider()).
	Jobs *jobs.Jobs
	// Logger gets what is not part of the conversation (default slog.Default()).
	Logger *slog.Logger
	// NewHub makes a conversation's MCP hub from the settings' servers (default mcp.NewHub).
	NewHub func(servers []config.MCPServer) Hub
	// NewCLIAgent makes the conversation's agent when the settings choose Claude Code or Codex
	// (nil = those agents are not available: ReadyConfig says so).
	NewCLIAgent func(spec CLISpec) (Agent, error)
	// CommandProblem says why the chosen CLI cannot start ("" = fine; default: no check).
	CommandProblem func(cfg config.Config) string
	// CLIModels lists a CLI agent's models for the header menu (default config.CLIModels).
	CLIModels func(agent string) []string
	// Endpoint is the address and token of the app's ipc server, where a CLI agent's bridge sends its
	// calls (nil = no server).
	Endpoint func() (address, token string)
}

// Checker is the one read-only checker of the App (*executor.Checker).
type Checker interface {
	tools.ReadOnlyChecker
	Close(ctx context.Context) error
}

// App holds what all conversations share. Create it with NewApp; Close it at the end.
type App struct {
	deps Deps
	log  *slog.Logger
	sink AppSink

	// Jobs is the background jobs registry; its watcher runs after StartJobs.
	Jobs *jobs.Jobs

	ctx    context.Context
	cancel context.CancelFunc
	kick   chan struct{}
	wg     sync.WaitGroup

	jobsMu     sync.Mutex
	mu         sync.Mutex
	convs      []*Conversation // the open conversations (the window's tabs), oldest first
	current    *Conversation   // the active one (the selected tab)
	checker    Checker
	checkerKey string
	catalog    CatalogHandle // G18: the Chemotion tool catalog (chemotion.go)
	catalogKey string
	// catalogFailed: when the catalog of catalogKey last failed to list (zero = not failed); see
	// ChemotionRetry.
	catalogFailed time.Time
	// catalogListing: the running listing of catalogKey's tools (nil = none); catalogTools its result.
	catalogListing chan struct{}
	catalogTools   []chemmcp.Tool
	tagsClient     *apiversions.Client
	// the model list: nil models = loading or failed
	models      []string
	modelsErr   string
	modelsKey   [2]string
	modelsKeyOK bool
	vision      map[string]*bool
	// the version check at a conversation's start: (url, installed tag) -> warning text ("" = fits)
	versionChecks map[[2]string]string

	sent sentLog // what the user typed (inputs.go)
}

// NewApp makes the App. sink may be nil.
func NewApp(deps Deps, sink AppSink) *App {
	a := &App{deps: deps, sink: sink, kick: make(chan struct{}, 1), vision: map[string]*bool{},
		versionChecks: map[[2]string]string{}}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	a.log = deps.Logger
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.deps.Workspace == "" {
		a.deps.Workspace = paths.WorkspaceDir()
	}
	a.Jobs = deps.Jobs
	if a.Jobs == nil {
		a.Jobs = jobs.New(a.kickJobs, jupyter.NewProvider())
	} else {
		a.Jobs.OnChange = a.kickJobs
	}
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		for {
			select {
			case <-a.ctx.Done():
				return
			case <-a.kick:
				a.jobsChanged()
			}
		}
	}()
	return a
}

// Workspace is the assistant's workspace.
func (a *App) Workspace() string { return a.deps.Workspace }

// StartJobs starts the jobs' watcher (it checks right away: jobs that ended while the app was closed).
func (a *App) StartJobs() { a.Jobs.Start() }

func (a *App) kickJobs() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

func (a *App) emit(e AppEvent) {
	if a.sink != nil {
		a.sink(e)
	}
}

// Close ends the open conversations (without waiting), stops the watcher and the checker kernel, and
// waits (at most wait) for the kernels' shutdown.
func (a *App) Close(wait time.Duration) {
	a.mu.Lock()
	open := append([]*Conversation(nil), a.convs...)
	a.mu.Unlock()
	for _, c := range open {
		c.Close()
	}
	a.Jobs.Stop()
	a.cancel()
	a.wg.Wait()
	done := make(chan struct{})
	go func() {
		for _, c := range open {
			c.Wait()
		}
		a.mu.Lock()
		checker := a.checker
		a.checker = nil
		a.mu.Unlock()
		if checker != nil {
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			_ = checker.Close(ctx)
		}
		{
			ctx, cancel := context.WithTimeout(context.Background(), wait)
			defer cancel()
			a.closeCatalog(ctx)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(wait):
	}
}

// CloseCurrent closes the active conversation (the UI then selects another tab or closes the window).
func (a *App) CloseCurrent() {
	if c := a.Current(); c != nil {
		c.Close()
	}
}

// Current is the active conversation (the selected tab), nil without one.
func (a *App) Current() *Conversation {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current != nil && a.current.IsClosed() {
		return nil
	}
	return a.current
}

// SetCurrent makes c the active conversation (the UI calls it when another tab is selected); a closed
// or unknown conversation is ignored.
func (a *App) SetCurrent(c *Conversation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, open := range a.convs {
		if open == c {
			a.current = c
			return
		}
	}
}

// Conversations are the open conversations, oldest first.
func (a *App) Conversations() []*Conversation {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*Conversation(nil), a.convs...)
}

// Find is the open conversation with this id (nil when it is not open).
func (a *App) Find(id string) *Conversation {
	if id == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, c := range a.convs {
		if c.ID() == id && !c.IsClosed() {
			return c
		}
	}
	return nil
}

func (a *App) windowClosed(c *Conversation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, open := range a.convs {
		if open == c {
			a.convs = append(a.convs[:i:i], a.convs[i+1:]...)
			break
		}
	}
	if a.current == c {
		a.current = nil
		if n := len(a.convs); n > 0 {
			a.current = a.convs[n-1]
		}
	}
}

// --- settings -----------------------------------------------------------------------------

func (a *App) loadConfig() (config.Config, error) {
	if a.deps.LoadConfig != nil {
		return a.deps.LoadConfig()
	}
	return config.LoadConfig(a.deps.LoadOptions)
}

func (a *App) rawConfig() *config.RawConfig {
	if a.deps.RawConfig != nil {
		return a.deps.RawConfig()
	}
	return config.ReadRawConfig(a.deps.LoadOptions)
}

func (a *App) newHub(servers []config.MCPServer) Hub {
	if a.deps.NewHub != nil {
		return a.deps.NewHub(servers)
	}
	return mcp.NewHub(servers)
}

func isCLI(agent string) bool {
	for _, cli := range config.CLIAgents {
		if cli == agent {
			return true
		}
	}
	return false
}

// ReadyConfig is _ready_config: the settings, or a *ProblemError with the text for the prompt.
func (a *App) ReadyConfig() (config.Config, error) {
	cfg, err := a.loadConfig()
	if err != nil {
		return config.Config{}, &ProblemError{err.Error() + SettingsHint}
	}
	if isCLI(cfg.Agent) && a.deps.NewCLIAgent == nil {
		return config.Config{}, &ProblemError{CLIAgentText + SettingsHint}
	}
	problem := config.AIProblem(a.rawConfig().Map)
	if problem == "" && isCLI(cfg.Agent) && a.deps.CommandProblem != nil {
		problem = a.deps.CommandProblem(cfg)
	}
	if problem != "" {
		return config.Config{}, &ProblemError{problem + SettingsHint}
	}
	if !prompts.ReferenceReady(a.deps.Workspace) {
		return config.Config{}, &ProblemError{fmt.Sprintf(ReferenceMissing, a.deps.Workspace) + SettingsHint}
	}
	return cfg, nil
}

// PromptHint is the line under the prompt: "Enter starts the assistant · Esc closes · Model: x · JupyterLab".
// width is the prompt's width from the settings (0 = unknown).
func (a *App) PromptHint() (hint string, width int) {
	cfg, err := a.loadConfig()
	if err != nil {
		return "Enter starts the assistant · Esc closes", 0
	}
	hint = fmt.Sprintf("Enter starts the assistant · Esc closes · %s: %s", config.AgentShort[cfg.Agent], config.ModelName(cfg.AIModel))
	if cfg.Jupyter() && !isCLI(cfg.Agent) {
		hint += " · JupyterLab"
	}
	return hint, cfg.PromptWidth
}

// RecentItem is one line of the prompt's list of conversations to continue.
type RecentItem struct {
	ID      string
	Title   string
	Tooltip string
	Age     string // "3 min ago"
	// Job is "job finished" (a report waits), "job running" or "".
	Job string
}

// Recent lists the newest saved conversations (the prompt).
func (a *App) Recent() []RecentItem {
	var items []RecentItem
	for _, entry := range history.Entries(RecentConversations) {
		item := RecentItem{ID: entry.ID, Title: entry.Title, Age: history.Age(entry.Updated), Tooltip: "Continue this conversation"}
		if entry.Model != "" {
			item.Tooltip = fmt.Sprintf("Continue this conversation (%s)", entry.Model)
		}
		for _, job := range a.Jobs.Undelivered(entry.ID) {
			if job.Wake {
				item.Job = "job finished"
				break
			}
		}
		if item.Job == "" {
			for _, job := range a.Jobs.List(entry.ID) {
				if job.Active() {
					item.Job = "job running"
					break
				}
			}
		}
		items = append(items, item)
	}
	return items
}

// Forget deletes a conversation from the history (the trash button of the prompt).
func (a *App) Forget(id string) error {
	history.Delete(id)
	return nil
}

// --- the read-only checker ---------------------------------------------------------------------

// checkerFor is the app's one checker (owner decision T14), made on first use and again when the
// JupyterLab settings change; nil without JupyterLab.
func (a *App) checkerFor(cfg config.Config) tools.ReadOnlyChecker {
	if !cfg.Jupyter() {
		return nil
	}
	key := strings.Join([]string{cfg.JupyterURL, cfg.JupyterToken, cfg.JupyterPassword, cfg.JupyterFolder,
		fmt.Sprint(cfg.JupyterVerifyTLS)}, "\x00")
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.checker != nil && a.checkerKey == key {
		return a.checker
	}
	if a.checker != nil {
		old := a.checker
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_ = old.Close(ctx)
		}()
	}
	if a.deps.NewChecker != nil {
		a.checker = a.deps.NewChecker(cfg)
	} else {
		a.checker = executor.NewChecker(jupyter.NewClient(jupyter.OptionsFrom(cfg)), cfg.JupyterFolder)
	}
	a.checkerKey = key
	return a.checker
}

func (a *App) newRunner(cfg config.Config, info executor.ConversationInfo) (Runner, error) {
	opts := executor.Options{Jobs: a.Jobs, Workspace: a.deps.Workspace, Logger: a.log, LoadConfig: a.loadConfig}
	if checker := a.checkerFor(cfg); checker != nil {
		opts.Checker = checker
	}
	if a.deps.NewRunner != nil {
		return a.deps.NewRunner(cfg, info, opts)
	}
	runner, err := executor.New(cfg, info, opts)
	if err != nil {
		return nil, err
	}
	return runner, nil
}

// --- the model list -----------------------------------------------------------------------------

// ModelsState is what the header's model menu shows.
func (a *App) ModelsState(current string) ModelsView {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.modelsStateLocked(current)
}

// ModelsFor is the menu's view and the model's vision from one snapshot of the list: read apart, the
// loader could finish in between (a view with the models but the vision of the empty list).
func (a *App) ModelsFor(cfg config.Config, current string) (ModelsView, *bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.modelsStateLocked(current), a.visionLocked(cfg, current)
}

func (a *App) modelsStateLocked(current string) ModelsView {
	view := ModelsView{Models: append([]string(nil), a.models...), Current: current}
	if a.modelsErr != "" {
		text := a.modelsErr
		if r := []rune(text); len(r) > MaxModelErrorChars {
			text = string(r[:MaxModelErrorChars-1]) + "…"
		}
		view.Status = "Could not load the models: " + text
	} else if a.models == nil {
		view.Status = "Loading models…"
	}
	view.Reload = a.models == nil && a.modelsErr != ""
	return view
}

// LoadModels loads the model list in a goroutine (the KI-Toolbox needs ~15 s), once per
// (ai_url, ai_token); again = "Load again" after an error.
func (a *App) LoadModels(cfg config.Config, again bool) {
	if isCLI(cfg.Agent) { // a CLI agent has a local list (cli_models)
		a.mu.Lock()
		a.modelsKey, a.modelsKeyOK = [2]string{cfg.Agent, ""}, true
		a.models, a.modelsErr, a.vision = append([]string{}, a.cliModelsFor(cfg.Agent)...), "", map[string]*bool{}
		a.mu.Unlock()
		a.modelsChanged()
		return
	}
	key := [2]string{cfg.AIURL, cfg.AIToken}
	a.mu.Lock()
	if a.modelsKeyOK && key == a.modelsKey && !(again && a.modelsErr != "") {
		a.mu.Unlock()
		return // loaded, or loading
	}
	a.modelsKey, a.modelsKeyOK = key, true
	a.models, a.modelsErr, a.vision = nil, "", map[string]*bool{}
	a.mu.Unlock()
	a.modelsChanged()
	go a.modelsWorker(cfg, key)
}

func (a *App) modelsWorker(cfg config.Config, key [2]string) {
	load := a.deps.ModelInfos
	if load == nil {
		load = agent.ModelInfos
	}
	ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
	defer cancel()
	infos, err := load(ctx, cfg.AIURL, cfg.AIToken)
	a.mu.Lock()
	if key != a.modelsKey {
		a.mu.Unlock()
		return
	}
	if err != nil {
		a.models, a.modelsErr = nil, err.Error()
		a.vision = map[string]*bool{}
	} else {
		a.models, a.modelsErr = make([]string, 0, len(infos)), ""
		a.vision = map[string]*bool{}
		for id, info := range infos {
			a.models = append(a.models, id)
			a.vision[id] = info.Vision
		}
		sort.Strings(a.models)
	}
	a.mu.Unlock()
	a.modelsChanged()
}

// Vision says whether model of cfg's endpoint takes images; nil while unknown (the list is loading,
// failed, or is another endpoint's).
func (a *App) Vision(cfg config.Config, model string) *bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.visionLocked(cfg, model)
}

func (a *App) visionLocked(cfg config.Config, model string) *bool {
	if a.models == nil || !a.modelsKeyOK || a.modelsKey != [2]string{cfg.AIURL, cfg.AIToken} {
		return nil
	}
	return a.vision[model]
}

func (a *App) modelsChanged() {
	a.emit(ModelsLoaded{})
	for _, c := range a.Conversations() {
		c.modelsChanged()
	}
}

// --- the version warning --------------------------------------------------------------------------

func (a *App) installedTag() string {
	if a.deps.InstalledTag != nil {
		return a.deps.InstalledTag()
	}
	return apiversions.InstalledTag(a.deps.Workspace)
}

func (a *App) listTags(ctx context.Context, cfg config.Config) ([]string, error) {
	if a.deps.ListTags != nil {
		return a.deps.ListTags(ctx)
	}
	a.mu.Lock()
	if a.tagsClient == nil {
		a.tagsClient = &apiversions.Client{Token: cfg.GithubToken}
	}
	client := a.tagsClient
	a.mu.Unlock()
	return client.ListTags(ctx)
}

// CheckChemotionVersion compares the server's ELN version with the installed chemotionapi in a
// goroutine and calls show(text) (from that goroutine) for a warning. Once per (url, installed tag):
// later conversations reuse the text, also an empty one; an unreadable server version is not cached.
func (a *App) CheckChemotionVersion(cfg config.Config, show func(text string)) {
	if cfg.URL == "" {
		return
	}
	key := [2]string{cfg.URL, a.installedTag()}
	a.mu.Lock()
	cached, ok := a.versionChecks[key]
	a.mu.Unlock()
	if ok {
		if cached != "" {
			show(cached)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
		defer cancel()
		server := a.deps.ServerVersion
		if server == nil {
			server = apiversions.ServerELNVersion
		}
		version, err := server(ctx, cfg.URL, cfg.VerifyTLS)
		if err != nil { // unreachable, no version on the page: nothing to say
			a.log.Info("Chemotion version not read", "error", err)
			return
		}
		tags, err := a.listTags(ctx, cfg)
		if err != nil { // offline: judged without the release list
			tags = nil
		}
		text := apiversions.CheckInstalled(version, tags, key[1], apiversions.SettingsAdvice)
		a.mu.Lock()
		a.versionChecks[key] = text
		a.mu.Unlock()
		if text != "" {
			show(text)
		}
	}()
}

// --- background jobs -------------------------------------------------------------------------------

// jobsChanged: a job started, ended or cannot be checked (jobs.Jobs.OnChange; AppEvents and the open
// conversation follow).
func (a *App) jobsChanged() {
	a.jobsMu.Lock() // one at a time: the main loop in Python
	defer a.jobsMu.Unlock()
	open := a.Conversations()
	openIDs := map[string]bool{}
	for _, c := range open {
		openIDs[c.ID()] = true
	}
	activeID := ""
	if conv := a.Current(); conv != nil {
		activeID = conv.ID()
	}
	for _, job := range a.Jobs.Undelivered("") {
		if !openIDs[job.Conversation] && history.Load(job.Conversation) == nil {
			a.Jobs.MarkDelivered([]jobs.Job{job}) // its conversation was deleted
		}
	}
	var notify []jobs.Job
	for _, job := range a.Jobs.Undelivered("") {
		if job.Report != "" && job.Wake && !job.Notified {
			notify = append(notify, job)
		}
	}
	for _, job := range notify {
		a.Jobs.Update(job.ID, "", func(j *jobs.Job) { j.Notified = true })
	}
	for _, conv := range open {
		conv.JobsChanged() // delivers this conversation's reports
	}
	for _, job := range notify {
		verb := map[string]string{"done": "finished", "failed": "failed", "lost": "stopped"}[job.State]
		if verb == "" {
			verb = job.State
		}
		a.emit(JobNotice{JobID: job.ID, Conversation: job.Conversation, Purpose: firstNonEmpty(job.Purpose, job.ID),
			Verb: verb, InOpenConversation: activeID != "" && job.Conversation == activeID})
	}
	a.emit(JobItems{Items: a.JobMenuItems()})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// JobMenuItems are the tray menu's entries below "New conversation": finished jobs to continue and
// how many still run (empty without any; a separator comes first).
func (a *App) JobMenuItems() []MenuItem {
	var items []MenuItem
	list := a.Jobs.List("")
	for _, job := range list {
		if job.IsFinished() && !job.Delivered && job.Wake && job.Report != "" {
			purpose := firstNonEmpty(job.Purpose, job.ID)
			if r := []rune(purpose); len(r) > 50 {
				purpose = string(r[:49]) + "…"
			}
			items = append(items, MenuItem{Label: fmt.Sprintf("Job %s: %s – continue…", job.State, purpose), Conversation: job.Conversation})
		}
	}
	running := 0
	for _, job := range list {
		if job.Active() {
			running++
		}
	}
	if running > 0 {
		s := "s"
		if running == 1 {
			s = ""
		}
		items = append(items, MenuItem{Label: fmt.Sprintf("%d background job%s running", running, s)})
	}
	if len(items) > 0 {
		items = append([]MenuItem{{Separator: true}}, items...)
	}
	return items
}

// Open results of OpenConversation.
const (
	OpenPresent = "present" // it is open in a tab: the UI selects that tab (it is the active conversation now)
	OpenSwitch  = "switch"  // not open: the UI opens it in a new tab (NewConversation{ResumeID})
)

// OpenConversation continues a conversation from the history (a job of it ended, the tray's entry): an
// open one becomes the active conversation, any other is to be opened in a new tab.
func (a *App) OpenConversation(id string) string {
	if c := a.Find(id); c != nil {
		a.SetCurrent(c)
		return OpenPresent
	}
	return OpenSwitch
}

// --- conversations ---------------------------------------------------------------------------------

// StartOptions say how a conversation starts.
type StartOptions struct {
	// Text is the first message; Attachments go with it (text "" with attachments = AttachmentsOnlyText).
	Text        string
	Attachments []string
	// Empty: the conversation view without a first message (Enter on an empty prompt, "New conversation").
	Empty bool
	// ResumeID continues a saved conversation (Text and Empty are ignored).
	ResumeID string
}

// NewConversation starts a conversation: new, empty or continued. The UI builds the conversation view,
// then calls Begin (and, once the window has grown, ShowSaved for a continued one). An error is a
// *ProblemError for the prompt; the conversations that are open stay open (each is a tab).
func (a *App) NewConversation(o StartOptions, sink Sink) (*Conversation, error) {
	var saved *history.Conversation
	if o.ResumeID != "" {
		saved = history.Load(o.ResumeID)
		if saved == nil {
			return nil, &ProblemError{CannotReadText}
		}
	}
	cfg, err := a.ReadyConfig()
	if err != nil {
		return nil, err
	}
	if o.ResumeID == "" && o.Text == "" && len(o.Attachments) > 0 && !o.Empty {
		o.Text = AttachmentsOnlyText
	}
	c, err := newConversation(a, cfg, o, saved, sink)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.convs = append(a.convs, c)
	a.current = c
	a.mu.Unlock()
	return c, nil
}

var errNoConversation = errors.New("no conversation")
