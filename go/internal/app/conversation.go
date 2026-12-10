package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/executor"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/mcp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// CloseWait is how long Close's background shutdown of the Chemotion kernel may take.
var CloseWait = 30 * time.Second

// Conversation is the controller of one conversation behind the window (AssistantWindow's logic). It
// implements agent.Executor: the agent's execute_* calls become Cards.
type Conversation struct {
	modelsMu sync.Mutex // serializes modelsChanged (see there)
	app      *App
	sink     Sink
	cfg      config.Config
	id       string
	agent    Agent
	hub      Hub // the conversation's MCP servers (never nil)
	runner   Runner
	chem     agent.ChemotionTools // G18: the chemotion_ tools (nil = skill mode)
	// runnerErr is why there is no runner (JupyterLab off or unusable).
	runnerErr string
	exchange  string
	workspace string
	saved     *history.Conversation
	empty     bool
	first     string
	firstAtts []string
	// jupyterProblem is why a set-up JupyterLab cannot be used ("" = none).
	jupyterProblem string
	recording      bool

	usageMu    sync.Mutex
	usageSeen  int            // chat completions already reported (UsageChanged)
	priorUsage map[string]any // the usage a continued conversation had before (notebook metadata)

	emitMu   sync.Mutex
	chatBusy bool

	// G14: the subagents of this conversation (subagents.go); subMu also orders their events.
	subMu   sync.Mutex
	subs    map[string]*subState
	subList []string // IDs in start order

	closed     atomic.Bool
	closedSent bool
	shutdown   chan struct{}

	mu            sync.Mutex
	title         string
	autoRun       string
	loading       bool
	busy          bool // a turn goroutine runs (until Send returned)
	ending        bool // its terminal event came
	turn          chan struct{}
	outcome       string
	savedMessages int
	cards         []*Card
	cardCount     int
	links         map[string]bool
	trainEvents   map[string]*training.Event
	ratings       map[int]int
	turns         []training.Turn
	trainModels   []string
	dirty         bool

	// The notebook's records (records.go): cards that ran, chat lines that are no messages.
	records      []notebook.Card
	notes        []notebook.Note
	recordsDirty bool

	// The copy in JupyterLab: the newest notebook, the upload in progress.
	copyMu     sync.Mutex
	uploadMu   sync.Mutex
	copyLatest []byte
	copySeq    int
	copyDone   int
	copyWG     sync.WaitGroup
}

var _ agent.Executor = (*Conversation)(nil)

func newConversation(app *App, cfg config.Config, o StartOptions, saved *history.Conversation, sink Sink) (*Conversation, error) {
	c := &Conversation{app: app, sink: sink, cfg: cfg, saved: saved, workspace: app.deps.Workspace,
		links: map[string]bool{}, trainEvents: map[string]*training.Event{}, ratings: map[int]int{},
		shutdown: make(chan struct{}), autoRun: cfg.AutoRun, first: o.Text, firstAtts: o.Attachments, empty: o.Empty,
		recording: training.RecordingEnabled(cfg)}
	if saved != nil {
		c.id = o.ResumeID
		c.title = saved.Title
		c.first, c.firstAtts, c.empty = "", nil, false
	} else {
		c.id = history.NewID()
		c.title = o.Text
	}
	c.jupyterProblem = config.JupyterProblem(app.rawConfig().Map)
	c.trainModels = []string{cfg.AIModel}

	if cfg.Jupyter() {
		c.exchange = history.ExchangeDir(c.id)
	}
	runner, err := app.newRunner(cfg, executor.ConversationInfo{ID: c.id, ExchangeDir: c.exchange})
	if err != nil {
		c.runnerErr = err.Error()
		c.runner = nil
	} else {
		c.runner = runner
	}
	if c.runner == nil {
		c.exchange = "" // no JupyterLab: no exchange folder in the prompt or the agent
	}

	c.chem = app.chemotionFor(cfg, c.runner != nil)
	c.hub = app.newHub(cfg.MCPServers)
	if isCLI(cfg.Agent) {
		// A CLI agent reaches the code only through the bridge's execute_python (no JupyterLab tools).
		cli, err := c.newCLIAgent()
		if err != nil {
			go c.hub.Close()
			if c.runner != nil {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), CloseWait)
					defer cancel()
					_ = c.runner.CloseChemotion(ctx)
				}()
			}
			return nil, &ProblemError{err.Error() + SettingsHint}
		}
		c.agent = cli
	} else {
		c.agent = c.newBuiltinAgent()
	}

	if c.recording && saved != nil {
		if record := training.Load(c.id); record != nil {
			for key, event := range record.Events {
				c.trainEvents[key] = event
			}
			for index, value := range record.Ratings {
				c.ratings[index] = value
			}
			c.turns = append(c.turns, record.Turns...)
			if models, ok := record.Meta["models"].([]any); ok && len(models) > 0 {
				c.trainModels = nil
				for _, m := range models {
					if s, ok := m.(string); ok {
						c.trainModels = append(c.trainModels, s)
					}
				}
			}
			if !contains(c.trainModels, cfg.AIModel) {
				c.trainModels = append(c.trainModels, cfg.AIModel)
			}
		}
	}
	if saved != nil {
		var messages []agent.Message
		for _, raw := range saved.Messages {
			var m agent.Message
			if jsonUnmarshal(raw, &m) == nil && m != nil {
				messages = append(messages, m)
			}
		}
		if sa, ok := c.agent.(SessionAgent); ok {
			// The CLI's session only continues in the same CLI; otherwise it gets a transcript.
			session := ""
			if saved.Agent == cfg.Agent {
				session = saved.Session
			}
			sa.RestoreSession(messages, saved.Roots, session)
		} else {
			c.agent.Restore(messages, saved.Roots)
		}
		c.savedMessages = len(c.agent.Messages()) - 1
		c.records = append(c.records, saved.Cards...)
		c.notes = append(c.notes, saved.Notes...)
		for _, rec := range c.records {
			c.cardCount = max(c.cardCount, rec.Number)
		}
		c.priorUsage = saved.Usage
		c.restoreSubagents(saved.Subagents)
		c.loading = true
	}
	return c, nil
}

// newBuiltinAgent is the built-in agent (OpenAI-compatible API) with the conversation's tools.
func (c *Conversation) newBuiltinAgent() Agent {
	app, cfg := c.app, c.cfg
	base := prompts.Options{Workspace: c.workspace, Jupyter: c.runner != nil, Exchange: c.exchange,
		SkillsDir: app.deps.SkillsDir, Developer: cfg.DeveloperMode, History: cfg.HistoryAccess,
		ChemotionMCP: c.chem != nil}
	main := base
	main.Subagents = true // G14: delegate_task
	prompt := prompts.SystemPrompt(main)
	return agent.New(agent.Options{
		URL: cfg.AIURL, Token: cfg.AIToken, Model: cfg.AIModel, SystemPrompt: prompt, Execute: c,
		MaxSubagents: MaxSubagents, Chemotion: c.chem, HistoryTurns: historyTurns(c.chem != nil),
		SubagentPrompt: func(s agent.Subagent) string {
			o := base // a copy: Subagents stays false in a child
			o.SubagentIndex, o.SubagentTask = s.Index, s.Task
			o.Developer = false // a child has no report_api_bug (agent.newChild)
			return prompts.SystemPrompt(o)
		},
		OnEvent: c.onAgentEvent, AutoRun: cfg.AutoRun, Exchange: c.exchange, Vision: app.Vision(cfg, cfg.AIModel), MCP: c.hub,
		Workspace: c.workspace, SkillsDir: app.deps.SkillsDir, HistoryAccess: cfg.HistoryAccess, Developer: cfg.DeveloperMode,
		Jobs: func() string { return app.Jobs.Info(c.id) },
		Lessons: func(args map[string]any) string {
			return tools.SaveLesson(args, c.workspace, nil)
		},
		ReportAPIBug: func(args map[string]any, origin string) string {
			fresh, err := app.loadConfig()
			if err != nil {
				fresh = cfg
			}
			return tools.ReportAPIBug(args, fresh, issues.Options{Workspace: c.workspace, Origin: origin}, nil)
		},
	})
}

// newCLIAgent is a command-line agent (Claude Code, Codex): its code goes through the bridge.
func (c *Conversation) newCLIAgent() (Agent, error) {
	app, cfg := c.app, c.cfg
	if app.deps.NewCLIAgent == nil {
		return nil, errors.New(CLIAgentText)
	}
	prompt := prompts.SystemPrompt(prompts.Options{Workspace: c.workspace, Developer: cfg.DeveloperMode, History: cfg.HistoryAccess,
		ChemotionMCP: c.chem != nil})
	spec := CLISpec{Config: cfg, SystemPrompt: prompt, OnEvent: c.onAgentEvent, AutoRun: cfg.AutoRun, Workspace: c.workspace}
	if app.deps.Endpoint != nil {
		spec.Address, spec.Token = app.deps.Endpoint()
	}
	return app.deps.NewCLIAgent(spec)
}

// --- accessors for the UI ---------------------------------------------------------------------

// ID is the conversation's id (the history file's name).
func (c *Conversation) ID() string { return c.id }

// Config is the settings the conversation started with.
func (c *Conversation) Config() config.Config { return c.cfg }

// Title is the conversation's title ("" until the first message of an empty conversation).
func (c *Conversation) Title() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.title
}

// Model is the conversation's current model.
func (c *Conversation) Model() string { return c.agent.Model() }

// ModelLabel is the header's "· <model>" text for model.
func (c *Conversation) ModelLabel(model string) string {
	return "· " + config.ModelName(model)
}

// AutoRun is the conversation's auto-run mode.
func (c *Conversation) AutoRun() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.autoRun
}

// Recording says whether teaching data is recorded (Good/Bad buttons).
func (c *Conversation) Recording() bool { return c.recording }

// HasJupyter says whether code can run (JupyterLab is configured and usable).
func (c *Conversation) HasJupyter() bool { return c.runner != nil }

// ExchangeDir is the local exchange folder ("" without JupyterLab).
func (c *Conversation) ExchangeDir() string { return c.exchange }

// Bridge is the conversation's JupyterLab bridge (Details panel downloads, notebook link); nil when the
// runner has none.
func (c *Conversation) Bridge() *jupyter.Bridge {
	if b, ok := c.runner.(interface{ Bridge() *jupyter.Bridge }); ok {
		return b.Bridge()
	}
	return nil
}

// NotebookURL is the link of the conversation's notebook ("" without JupyterLab).
func (c *Conversation) NotebookURL() string {
	if n, ok := c.runner.(interface{ NotebookURL() string }); ok {
		return n.NotebookURL()
	}
	if b := c.Bridge(); b != nil {
		return b.NotebookURL()
	}
	return ""
}

// IsClosed says whether Close was called.
func (c *Conversation) IsClosed() bool { return c.closed.Load() }

// Working says whether a turn runs or the chat is busy.
func (c *Conversation) Working() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.busy
}

// WaitingCards is the number of cards that wait for the user ("· n waiting for confirmation").
func (c *Conversation) WaitingCards() int {
	n := 0
	for _, card := range c.cardList() {
		if card.View().State == StateWaiting {
			n++
		}
	}
	return n
}

func (c *Conversation) cardList() []*Card {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*Card(nil), c.cards...)
}

// Messages are the agent's messages (a copy; the first is the system prompt).
func (c *Conversation) Messages() []agent.Message { return c.agent.Messages() }

// --- events -----------------------------------------------------------------------------------

// emit sends an event; nothing after Close except Closed.
func (c *Conversation) emit(e Event) {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	if c.closed.Load() {
		if _, ok := e.(Closed); !ok || c.closedSent {
			return
		}
		c.closedSent = true
	}
	if b, ok := e.(Busy); ok {
		c.chatBusy = b.Busy
	}
	if c.sink != nil {
		c.sink(e)
	}
}

func (c *Conversation) setBusy(busy bool, status string) { c.emit(Busy{Busy: busy, Status: status}) }

func (c *Conversation) note(n Note) { c.emit(n) }

func (c *Conversation) isChatBusy() bool {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	return c.chatBusy
}

// --- starting ---------------------------------------------------------------------------------

// Begin starts the conversation once the UI shows it: the title and the model menu, the model list
// and the version check, then the first message (a new conversation) or nothing (an empty one: focus
// the input yourself once the window has grown; a continued one: ShowSaved).
func (c *Conversation) Begin() {
	c.emit(Title{c.Title()})
	c.emitStoredUsage()
	c.emit(RunModeChanged{c.AutoRun()})
	c.app.LoadModels(c.cfg, false)
	c.modelsChanged()
	c.emit(c.jobsMenu())
	c.addJobLinks()
	c.checkVersion()
	if c.saved != nil {
		c.setBusy(true, "Loading the conversation…")
		return
	}
	c.jupyterNote()
	if !c.empty {
		c.Send(SendOptions{Text: c.first, Attachments: c.firstAtts})
	}
}

// ShowSaved shows a continued conversation, once the window has grown (the history is laid out once, at
// the final width): the replay of its end, the notes, the jobs that ended while it was closed. Does
// nothing for another conversation.
func (c *Conversation) ShowSaved() {
	c.mu.Lock()
	if !c.loading {
		c.mu.Unlock()
		return
	}
	c.loading = false
	c.mu.Unlock()
	if c.IsClosed() {
		return
	}
	c.setBusy(false, "")
	c.mu.Lock()
	cards, notes := append([]notebook.Card(nil), c.records...), append([]notebook.Note(nil), c.notes...)
	c.mu.Unlock()
	c.emit(Replay{NewReplayerFull(c.agent.Messages()[1:], cards, notes, c.exchange, c.subagentRecords())})
	c.note(Note{Text: "Continued from the history.", Icon: IconHistory, CSS: CSSDim})
	if c.runner != nil && c.hasJupyterCall() {
		c.addLink(Link{Section: "JupyterLab", Text: "Notebook of this conversation", URL: c.NotebookURL()})
	}
	c.conversationLinks(true)
	c.jupyterNote()
	c.emit(FocusInput{})
	go c.deliverJobs() // jobs that ended while it was closed
}

func (c *Conversation) hasJupyterCall() bool {
	c.mu.Lock()
	for _, rec := range c.records { // a subagent's calls are not in the main agent's messages
		if rec.Subagent != "" && rec.Target == executor.TargetJupyter {
			c.mu.Unlock()
			return true
		}
	}
	c.mu.Unlock()
	for _, message := range c.agent.Messages() {
		for _, call := range toolCalls(message) {
			if function, _ := call["function"].(map[string]any); function != nil && function["name"] == "execute_jupyter" {
				return true
			}
		}
	}
	return false
}

func (c *Conversation) jupyterNote() {
	switch {
	case c.runner != nil:
	case c.jupyterProblem != "":
		c.note(Note{Text: "JupyterLab is off for this conversation: " + c.jupyterProblem, Icon: IconWarning, CSS: CSSError,
			Actions: []Action{{Label: "Open settings", Kind: ActionConfig}}})
	case c.cfg.Jupyter() && c.runnerErr != "":
		c.note(Note{Text: c.runnerErr, Icon: IconWarning, CSS: CSSError, Actions: []Action{{Label: "Open settings", Kind: ActionConfig}}})
	default:
		c.note(Note{Text: executor.JupyterRequired, Icon: IconWarning, CSS: CSSError,
			Actions: []Action{{Label: "Open settings", Kind: ActionConfig}}})
	}
}

func (c *Conversation) checkVersion() {
	c.app.CheckChemotionVersion(c.cfg, func(text string) { go c.showVersionNote(text) })
}

// showVersionNote waits for a running turn to end (a note would cut a streamed answer in two).
func (c *Conversation) showVersionNote(text string) {
	for tries := 0; ; tries++ {
		if c.IsClosed() {
			return
		}
		if !c.Working() || tries >= VersionNoteTries {
			break
		}
		time.Sleep(VersionNoteRetry)
	}
	c.note(Note{Text: text, Icon: IconWarning, CSS: CSSError, Actions: []Action{{Label: "Open settings", Kind: ActionConfig}}})
}

// --- models -----------------------------------------------------------------------------------

func (c *Conversation) modelsChanged() {
	// Begin and the App's model loader call this from different goroutines: reading the list, setting
	// the agent's vision and emitting the view happen as one step, so a call that read the list before
	// it was loaded cannot overwrite the loader's vision afterwards.
	c.modelsMu.Lock()
	defer c.modelsMu.Unlock()
	model := c.agent.Model()
	view, vision := c.app.ModelsFor(c.cfg, model)
	c.agent.SetVision(vision)
	c.emit(view)
}

// ReloadModels is "Load again" after the model list failed.
func (c *Conversation) ReloadModels() { c.app.LoadModels(c.cfg, true) }

// SetModel switches the conversation's model from the next request on; the settings' default for new
// conversations is unchanged.
func (c *Conversation) SetModel(model string) {
	if model == "" || model == c.agent.Model() {
		return
	}
	c.agent.SetModel(model)
	c.mu.Lock()
	if !contains(c.trainModels, model) {
		c.trainModels = append(c.trainModels, model)
	}
	c.mu.Unlock()
	c.emit(ModelSwitched{Model: model, Label: c.ModelLabel(model)})
	modelNote := Note{Text: "Model: " + config.ModelName(model), Icon: IconModel, CSS: CSSDim}
	c.addNote(modelNote)
	c.note(modelNote)
	c.modelsChanged()
}

// SetAutoRun switches the auto-run mode for this conversation (and the agent's tool descriptions); the
// settings' default for new conversations is unchanged.
func (c *Conversation) SetAutoRun(mode string) {
	valid := false
	for _, m := range config.AutoRunModes {
		valid = valid || m == mode
	}
	c.mu.Lock()
	if !valid || mode == c.autoRun {
		c.mu.Unlock()
		return
	}
	c.autoRun = mode
	c.mu.Unlock()
	c.agent.SetAutoRun(mode)
	c.emit(RunModeChanged{mode})
}

// --- sending ----------------------------------------------------------------------------------

// SendOptions are what the user sends: the typed text, the attached files and folders, and the
// Explorer selection (the mention texts of the chip, empty = none or left out).
type SendOptions struct {
	Text        string
	Attachments []string
	Selected    []string
}

// Send sends a message (AssistantWindow._send). It returns false when the agent is busy (nothing
// happens) or the conversation is closed.
func (c *Conversation) Send(o SendOptions) bool {
	if !c.beginTurn() {
		return false
	}
	// Reports the agent has not had yet (e.g. cancelled jobs) go first.
	reports := c.reports()
	c.mu.Lock()
	if c.title == "" { // first message of an empty conversation
		title := o.Text
		if title == "" {
			names := make([]string, len(o.Attachments))
			for i, p := range o.Attachments {
				names[i] = filepath.Base(p)
			}
			title = strings.Join(names, ", ")
		}
		c.title = title
		c.mu.Unlock()
		c.emit(Title{title})
	} else {
		c.mu.Unlock()
	}
	typed := o.Text + prompts.SelectionNote(o.Selected)
	message := typed
	if len(reports) > 0 {
		message = c.takeReports(reports) + jobs.UserText + typed
	}
	c.emit(UserMessage{Text: o.Text, Attachments: o.Attachments, Selected: o.Selected})
	c.setBusy(true, "Working…")
	mcpAdmin := tools.MCPCommand(o.Text)
	c.runTurn(func() {
		if mcpAdmin {
			c.agent.SendMCPAdmin(message, o.Attachments)
		} else {
			c.agent.Send(message, o.Attachments)
		}
	})
	return true
}

// beginTurn claims the agent for a turn; false while one runs or after Close. A turn whose answer is
// complete but whose goroutine has not returned yet is waited for.
func (c *Conversation) beginTurn() bool {
	for {
		c.mu.Lock()
		if c.closed.Load() || c.loading {
			c.mu.Unlock()
			return false
		}
		if !c.busy {
			c.busy, c.ending = true, false
			c.turn = make(chan struct{})
			c.mu.Unlock()
			return true
		}
		if !c.ending {
			c.mu.Unlock()
			return false
		}
		turn := c.turn
		c.mu.Unlock()
		<-turn
	}
}

// runTurn runs the agent's call in a goroutine; busy was claimed by beginTurn.
func (c *Conversation) runTurn(fn func()) {
	go func() {
		fn()
		c.mu.Lock()
		c.busy = false
		outcome := c.outcome
		c.outcome = ""
		close(c.turn)
		c.mu.Unlock()
		if outcome == "done" {
			c.deliverJobs() // a job may have ended during the turn
		}
	}()
}

// Retry repeats the request after an error, maybe with another model.
func (c *Conversation) Retry() {
	if !c.beginTurn() {
		return
	}
	c.emit(ClearActions{})
	c.setBusy(true, "Working…")
	c.runTurn(c.agent.Retry)
}

// Cancel stops a running turn (Escape, the Stop button).
func (c *Conversation) Cancel() {
	if c.Working() {
		c.setBusy(true, "Stopping…")
		c.agent.Cancel()
	}
}

// onAgentEvent turns the agent's events into chat events and saves.
func (c *Conversation) onAgentEvent(kind string, data any) {
	if c.closed.Load() {
		return
	}
	streaming := kind == "text" || kind == "thinking"
	if ev, ok := data.(agent.SubagentEvent); ok && kind == agent.EventSubagentEvent {
		streaming = ev.Kind == "text" || ev.Kind == "thinking" // a child's stream: no usage change
	}
	if !streaming {
		c.checkUsage()
	}
	switch kind {
	case agent.EventSubagentStart, agent.EventSubagentEvent, agent.EventSubagentEnd:
		c.onSubagentEvent(kind, data) // from several goroutines at once; never touches the main chat's stream
		return
	case "text":
		text, _ := data.(string)
		c.emit(Text{text})
		c.setBusy(true, "Writing…")
	case "thinking":
		c.setBusy(true, "Thinking…")
	case "status":
		text, _ := data.(string)
		c.setBusy(true, text)
	case "warning":
		text, _ := data.(string)
		c.note(Note{Text: text, Icon: IconWarning, CSS: CSSError})
	case "tool":
		text, _ := data.(string)
		c.note(Note{Text: text, Icon: IconNote, CSS: CSSDim})
		c.setBusy(true, "Working…")
	case "image":
		m, _ := data.(map[string]any)
		summary, _ := m["summary"].(string)
		image, _ := m["data"].([]byte)
		mime, _ := m["mime"].(string)
		path, _ := m["path"].(string)
		c.emit(ImageNote{Summary: summary, Data: image, Mime: mime, Path: path})
		c.setBusy(true, "Looking…")
	case "error":
		text, _ := data.(string)
		c.note(Note{Text: text, Icon: IconError, CSS: CSSError,
			Actions: []Action{{Label: "Retry", Kind: ActionRetry}, {Label: "Change model…", Kind: ActionModel}}})
		c.setBusy(false, "")
	case "stopped":
		c.note(Note{Text: "Stopped.", Icon: IconStop, CSS: CSSDim})
		c.setBusy(false, "")
	case "done":
		c.setBusy(false, "")
	}
	if kind == "done" || kind == "error" || kind == "stopped" {
		c.mu.Lock()
		c.ending, c.outcome = true, kind
		if c.recording {
			c.turns = append(c.turns, training.Turn{Outcome: kind, At: nowSeconds()})
			c.dirty = true
		}
		c.mu.Unlock()
		if c.recording && kind == "done" {
			c.offerRating()
		}
		c.saveHistory()
		c.emit(TurnEnded{kind})
		c.emit(FocusInput{})
	}
}

func nowSeconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// --- history and teaching data --------------------------------------------------------------------

func asAny(messages []agent.Message) []any {
	out := make([]any, len(messages))
	for i, m := range messages {
		out[i] = m
	}
	return out
}

// SaveHistory stores the conversation (after every answer and on close), only when it changed.
func (c *Conversation) SaveHistory() { c.saveHistory() }

func (c *Conversation) saveHistory() {
	// Without the system prompt, view_page's images as text notes (no base64 on disk).
	messages := agent.WithoutImages(c.agent.Messages()[1:], "")
	hasUser := false
	for _, m := range messages {
		hasUser = hasUser || m["role"] == "user"
	}
	if !hasUser {
		return
	}
	c.mu.Lock()
	recording, dirty, saved, title, recordsDirty := c.recording, c.dirty, c.savedMessages, c.title, c.recordsDirty
	notes := append([]notebook.Note(nil), c.notes...)
	c.mu.Unlock()
	if recording && (len(messages) != saved || dirty) {
		c.saveTraining()
	}
	cards := c.cardRecords()
	if c.closed.Load() && c.hasPendingCards() {
		recordsDirty = true // cards still waiting are saved as not run
	}
	if len(messages) == saved && !recordsDirty {
		return
	}
	roots := c.agent.Attachments()
	session := ""
	if sa, ok := c.agent.(SessionAgent); ok {
		session = sa.Session()
	}
	data, err := history.SaveWith(c.id, title, config.ModelName(c.agent.Model()), messages, roots, c.cfg.Agent, session,
		history.Extras{Cards: cards, Notes: notes, Usage: c.usageSnapshot(), Subagents: c.subagentRecords(), Setup: c.notebookSetup()})
	if err != nil {
		c.app.log.Warn("Could not save the conversation", "error", err)
		return
	}
	c.mu.Lock()
	c.savedMessages = len(messages)
	c.recordsDirty = false
	c.mu.Unlock()
	c.copyToJupyter(data)
	c.conversationLinks(false)
}

// notebookSetup is what the notebook's setup cell needs (G15, T40): the ELN URL and TLS setting and
// chemotion_api's folder on the Jupyter server; nil without JupyterLab (no snippet ever ran there).
func (c *Conversation) notebookSetup() *notebook.Setup {
	if c.runner == nil {
		return nil
	}
	s := &notebook.Setup{ELNURL: c.cfg.URL, VerifyTLS: c.cfg.VerifyTLS}
	// The ELN the snippets actually ran against (the settings may have changed since the start).
	if r, ok := c.runner.(interface{ ELN() (string, bool, bool) }); ok {
		if url, verify, ran := r.ELN(); ran {
			s.ELNURL, s.VerifyTLS = url, verify
		}
	}
	if r, ok := c.runner.(interface{ ReleaseDir() string }); ok {
		s.ReleaseDir = r.ReleaseDir()
	}
	return s
}

// saveTraining writes the teaching-data record (a small local file, like the history); failures are
// only logged.
func (c *Conversation) saveTraining() {
	if !c.recording {
		return
	}
	messages := agent.WithoutImages(c.agent.Messages(), "")
	system := ""
	if len(messages) > 0 {
		system = agent.MessageText(messages[0]["content"])
	}
	toolDefs := c.agent.ToolDefinitions()
	toolList := make([]any, len(toolDefs))
	for i, t := range toolDefs {
		toolList[i] = t
	}
	c.mu.Lock()
	events := make(map[string]*training.Event, len(c.trainEvents))
	for key, event := range c.trainEvents {
		copied := *event
		events[key] = &copied
	}
	ratings := make(map[int]int, len(c.ratings))
	for k, v := range c.ratings {
		ratings[k] = v
	}
	turns := append([]training.Turn(nil), c.turns...)
	models := append([]string(nil), c.trainModels...)
	autoRun := c.autoRun
	c.mu.Unlock()
	meta := training.ConversationMeta(training.MetaInput{Agent: c.cfg.Agent, Model: c.agent.Model(), Models: models,
		AutoRun: autoRun, Jupyter: c.cfg.Jupyter(), SystemPrompt: system, Workspace: c.workspace})
	err := training.Record(c.id, training.Data{Messages: asAny(messages), Tools: toolList, Events: events,
		Ratings: ratings, Turns: turns, Meta: meta})
	if err != nil { // recording must never disturb the conversation
		c.app.log.Warn("Could not record the training data", "error", err)
		return
	}
	c.mu.Lock()
	c.dirty = false
	c.mu.Unlock()
}

// offerRating: under the answer that ended a turn, Good/Bad buttons (teaching data).
func (c *Conversation) offerRating() {
	messages := c.agent.Messages()
	for index := len(messages) - 1; index > 0; index-- {
		if messages[index]["role"] != "assistant" {
			continue
		}
		if tools.PyStrip(agent.MessageText(messages[index]["content"])) == "" {
			return
		}
		c.mu.Lock()
		value := c.ratings[index]
		c.mu.Unlock()
		c.emit(RatingOffer{Index: index, Value: value})
		return
	}
}

// Rate records the rating of the answer at message index (1 good, -1 bad, 0 none).
func (c *Conversation) Rate(index, value int) {
	c.mu.Lock()
	if value != 0 {
		c.ratings[index] = value
	} else {
		delete(c.ratings, index)
	}
	c.dirty = true
	c.mu.Unlock()
	c.saveTraining()
}

// decide fills a training event in (under the conversation's lock: saveTraining copies them).
func (c *Conversation) decide(event *training.Event, d training.Decision) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := training.Decide(event, d); err != nil {
		c.app.log.Warn("Could not record the decision", "error", err)
		return
	}
	c.dirty = true
}

// --- the cards (agent.Executor) --------------------------------------------------------------------

// Execute is the agent's execute_python/execute_jupyter/start_jupyter_job call: a Card in
// the conversation; it returns the text for the model once the user ran or rejected it (or auto-run did).
func (c *Conversation) Execute(ctx context.Context, purpose, code, target, tool string) string {
	if c.closed.Load() {
		return "ChemAssistent has no open conversation; the code did not run."
	}
	var readOnly ReadOnlyFunc
	mcpReadOnly := false
	if isMCPTarget(target) {
		if c.hub == nil {
			return "This conversation has no MCP servers; nothing ran."
		}
		mcpReadOnly = target == executor.TargetMCP && c.hub.ReadOnly(tool)
	} else {
		if c.runner == nil {
			if c.runnerErr != "" && c.cfg.Jupyter() {
				return "Not run: " + c.runnerErr
			}
			return executor.JupyterRequired
		}
		readOnly = c.runner.ReadOnly
	}
	auto, reason := DecideAuto(ctx, c.AutoRun(), target, code, mcpReadOnly, readOnly)
	card := &Card{conv: c, req: executor.Request{Purpose: purpose, Code: code, Target: target, Tool: tool},
		when: time.Now(), auto: auto, reason: reason, state: StateWaiting, done: make(chan struct{})}
	if call, ok := agent.ChemotionCallFrom(ctx); ok && target == executor.TargetChemotion {
		card.chem = &call
	}
	card.status = card.waitingStatus()
	callID, sub := agent.CallFrom(ctx)
	if callID == "" && sub == nil {
		callID = c.agent.CurrentCallID()
	}
	card.callID = callID
	subLabel := ""
	if sub != nil {
		card.subagent = sub.ID
		subLabel = fmt.Sprintf("Subagent %d: ", sub.Index)
	}
	card.turn = c.turnCount()
	c.mu.Lock()
	c.cardCount++
	card.number = c.cardCount
	if c.recording && callID != "" && sub == nil { // a child's calls are not in the recorded messages
		toolName := ToolNames[target]
		if toolName == "" {
			toolName = "execute_python"
		}
		if target == executor.TargetMCP || card.chem != nil {
			toolName = tool // the MCP tool's name; a chemotion_ tool's prefixed name
		}
		card.event = training.NewEvent(callID, toolName, target, purpose, code)
		c.trainEvents[callID] = card.event
		c.dirty = true
	}
	c.cards = append(c.cards, card)
	c.mu.Unlock()

	c.emit(CardAdded{Card: card.View(), Present: auto == "", Handle: card})
	info := TargetOf(target)
	text := fmt.Sprintf("#%d %s", card.number, firstNonEmpty(purpose, "Code"))
	switch target {
	case executor.TargetJupyter:
		text += " · JupyterLab"
	case executor.TargetJob:
		text += " · JupyterLab job"
	case executor.TargetMCP:
		text += " · MCP"
	}
	if card.chem != nil {
		text += " · " + ChemotionTag(ChemotionLabel(*card.chem))
	}
	if auto != "" {
		text += " · auto-run"
	}
	if sub == nil { // a subagent's card sits in its block: no line in the main chat
		c.note(Note{Text: text, Icon: IconRun, CSS: CSSDim})
	}
	if auto != "" {
		c.setBusy(true, "Running automatically…")
		card.start(code)
	} else {
		c.setBusy(true, subLabel+fmt.Sprintf("Waiting for you to confirm or reject the %s in the conversation…", info.Noun))
	}

	select {
	case <-card.done:
	case <-ctx.Done():
		card.abandon()
		return executor.StoppedText
	}
	if c.isChatBusy() {
		c.setBusy(true, c.workingStatus())
	}
	card.mu.Lock()
	r := card.reply
	card.mu.Unlock()
	if r == nil {
		return executor.StoppedText
	}
	return r.text
}

// run runs a decided request in the runner.
func (c *Conversation) run(ctx context.Context, req executor.Request) executor.Result {
	if isMCPTarget(req.Target) {
		return c.runMCP(ctx, req)
	}
	if c.runner == nil {
		return executor.Failure(executor.JupyterRequired)
	}
	return c.runner.Run(ctx, req)
}

// MCPTimeout is the timeout of an MCP tool call when the settings cannot be read.
const MCPTimeout = 300 * time.Second

// runMCP is McpExecution: a tool call, adding or removing a server, through the conversation's hub.
func (c *Conversation) runMCP(ctx context.Context, req executor.Request) executor.Result {
	var out mcp.Outcome
	switch req.Target {
	case executor.TargetMCP:
		timeout := MCPTimeout
		if cfg, err := c.app.loadConfig(); err == nil && cfg.ExecutionTimeout > 0 {
			timeout = time.Duration(cfg.ExecutionTimeout) * time.Second
		}
		out = c.hub.Call(ctx, req.Tool, req.Code, timeout)
	case executor.TargetMCPAdd:
		out = c.hub.Add(ctx, req.Code)
	default:
		out = c.hub.Remove(req.Code)
	}
	return executor.Result{OK: out.OK, Stdout: out.Stdout, Result: out.Result, Error: out.Error}
}

func (c *Conversation) cardResult(target string, res executor.Result) *CardResult {
	r := &CardResult{OK: res.OK, Stdout: res.Stdout, Error: res.Error, Images: res.Images, ExchangedFiles: res.ExchangedFiles(),
		Notes: res.Notes, NotebookURL: res.NotebookURL, Job: res.Job, NewKernel: res.NewKernel}
	if res.OK {
		r.Value, r.HasValue = res.Value, res.HasValue
		if s := strings.TrimSpace(string(res.Result)); s != "" && s != "null" {
			r.Result = res.Result
		}
	}
	return r
}

// collectLinks are the links one run showed (the Links tab): Chemotion elements of the result,
// the notebook, the exchanged files.
func (c *Conversation) collectLinks(source, target string, result *CardResult, res executor.Result) []Link {
	var links []Link
	if res.OK && target == executor.TargetChemotion {
		for _, link := range ResultLinks(res.Result) {
			link.Source = source
			links = append(links, link)
		}
	}
	if res.NotebookURL != "" {
		text := "Notebook of this conversation"
		if res.Job != "" {
			purpose := strings.TrimSpace(strings.TrimPrefix(source, "#"))
			_, purpose, _ = strings.Cut(purpose, " ")
			text = "Job notebook: " + firstNonEmpty(purpose, res.Job)
		}
		links = append(links, Link{Section: "JupyterLab", Text: text, URL: res.NotebookURL, Source: source})
	}
	for _, path := range res.ExchangedFiles() {
		links = append(links, Link{Section: "Exchange folder", Text: filepath.Base(path), URL: FileURI(path), Source: source})
	}
	return links
}

// addLink sends a link once per URL.
func (c *Conversation) addLink(link Link) {
	c.mu.Lock()
	if c.links[link.URL] {
		c.mu.Unlock()
		return
	}
	c.links[link.URL] = true
	c.mu.Unlock()
	c.emit(LinkAdded{link})
}

// --- background jobs ------------------------------------------------------------------------------

func (c *Conversation) jobsMenu() JobsMenu {
	list := c.app.Jobs.List(c.id)
	menu := JobsMenu{Visible: len(list) > 0}
	running := 0
	for _, job := range list {
		if job.Active() {
			running++
		}
	}
	if running > 0 {
		menu.Label = fmt.Sprintf("%d running", running)
	} else {
		s := "s"
		if len(list) == 1 {
			s = ""
		}
		menu.Label = fmt.Sprintf("%d job%s", len(list), s)
	}
	now := nowSeconds()
	for i := len(list) - 1; i >= 0; i-- {
		job := list[i]
		purpose := firstNonEmpty(job.Purpose, job.ID)
		if r := []rune(purpose); len(r) > 60 {
			purpose = string(r[:59]) + "…"
		}
		end := now
		if job.Finished != nil && *job.Finished != 0 {
			end = *job.Finished
		}
		item := JobItem{ID: job.ID, Label: fmt.Sprintf("%s · %s · %s", purpose, job.State, jobs.Duration(end-job.Started)),
			NotebookURL: job.NotebookURL, CanCancel: job.State == "running"}
		if job.Problem != "" {
			p := []rune(job.Problem)
			if len(p) > MaxModelErrorChars {
				p = p[:MaxModelErrorChars]
			}
			item.Problem = "Cannot check it: " + string(p)
		}
		menu.Items = append(menu.Items, item)
	}
	return menu
}

// JobsMenu is the header's jobs menu now (the UI refreshes it every JobMenuRefresh while it is closed,
// the run times change).
func (c *Conversation) JobsMenu() JobsMenu { return c.jobsMenu() }

// JobMenuRefresh is how often the jobs menu's run times are refreshed.
const JobMenuRefresh = 60 * time.Second

func (c *Conversation) addJobLinks() {
	for _, job := range c.app.Jobs.List(c.id) {
		c.addLink(Link{Section: "JupyterLab", Text: "Job notebook: " + firstNonEmpty(job.Purpose, job.ID), URL: job.NotebookURL})
	}
}

// CancelJob cancels a background job of this conversation; the assistant learns about it with the
// next message.
func (c *Conversation) CancelJob(id string) {
	purpose := ""
	for _, job := range c.app.Jobs.List(c.id) {
		if job.ID == id {
			purpose = job.Purpose
		}
	}
	c.app.Jobs.Cancel(id)
	c.note(Note{Text: fmt.Sprintf("Cancelling background job %s (%s); the assistant learns about it with your next message.",
		id, firstNonEmpty(purpose, "no purpose")), Icon: IconStop, CSS: CSSDim})
	c.emit(c.jobsMenu())
}

// JobsChanged: a job started, ended or cannot be checked.
func (c *Conversation) JobsChanged() {
	if c.IsClosed() {
		return
	}
	c.emit(c.jobsMenu())
	c.addJobLinks()
	c.deliverJobs()
}

// reports are the jobs of this conversation whose report the agent has not had yet.
func (c *Conversation) reports() []jobs.Job {
	var out []jobs.Job
	for _, job := range c.app.Jobs.Undelivered(c.id) {
		if job.Report != "" {
			out = append(out, job)
		}
	}
	return out
}

// takeReports shows the reports as notes, marks them delivered and returns the message text.
func (c *Conversation) takeReports(reports []jobs.Job) string {
	parts := make([]string, len(reports))
	for i, job := range reports {
		c.note(Note{Text: firstLine(job.Report), Icon: IconJob, CSS: CSSDim})
		parts[i] = tools.Clip(job.Report)
	}
	c.app.Jobs.MarkDelivered(reports)
	return jobs.ReportHeader + strings.Join(parts, ReportSeparator)
}

// deliverJobs: jobs ended, so their reports go to the agent as a new turn once it is idle.
func (c *Conversation) deliverJobs() {
	c.mu.Lock()
	skip := c.closed.Load() || c.loading || c.busy
	c.mu.Unlock()
	if skip {
		return
	}
	reports := c.reports()
	wake := false
	for _, job := range reports {
		wake = wake || job.Wake
	}
	if !wake { // only cancelled jobs: they go with the next message
		return
	}
	if !c.beginTurn() {
		return
	}
	c.emit(ClearActions{})
	text := c.takeReports(reports)
	c.setBusy(true, "Working…")
	c.runTurn(func() { c.agent.Send(text, nil) })
}

// --- closing --------------------------------------------------------------------------------------

// Close ends the conversation: the history is saved as far as it got, the agent is cancelled first, then
// the cards are closed and the Chemotion kernel is shut down in the background (Wait waits for that).
// The UI closes the window; no event follows but Closed.
func (c *Conversation) Close() {
	if c.closed.Swap(true) {
		return
	}
	// A turn still running is saved as far as it got; restore() answers its open calls.
	c.saveHistoryClosing()
	c.agent.Cancel()
	history.DropUnsavedDownloads(c.id)
	for _, card := range c.cardList() {
		card.Close()
	}
	c.emit(Closed{})
	c.app.windowClosed(c)
	var closing sync.WaitGroup
	if c.hub != nil { // the servers are stopped in the background (killing a tree can take a few seconds)
		closing.Add(1)
		go func() {
			defer closing.Done()
			c.hub.Close()
		}()
	}
	closing.Add(1)
	go func() { // the last copy of the notebook in JupyterLab
		defer closing.Done()
		c.copyWG.Wait()
	}()
	if c.runner != nil {
		closing.Add(1)
		go func() {
			defer closing.Done()
			ctx, cancel := context.WithTimeout(context.Background(), CloseWait)
			defer cancel()
			if err := c.runner.CloseChemotion(ctx); err != nil {
				c.app.log.Info("The Chemotion kernel did not shut down cleanly", slog.String("error", err.Error()))
			}
		}()
	}
	go func() {
		closing.Wait()
		close(c.shutdown)
	}()
}

// saveHistoryClosing is saveHistory after closed was set (the events are dropped, the file is not).
func (c *Conversation) saveHistoryClosing() { c.saveHistory() }

// Wait waits for the background shutdown that Close started.
func (c *Conversation) Wait() {
	if !c.closed.Load() {
		return
	}
	<-c.shutdown
}
