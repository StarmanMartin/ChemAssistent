// Package app is the GTK-free core of the window: the conversation controller behind
// AssistantWindow (port of the logic parts of app.py) and the App that holds what all conversations
// share (settings, the read-only checker, the jobs registry, the model list, version checks).
//
// The UI (package ui) never touches the agent or the executor. It starts a conversation with
// App.Start, passes a Sink that receives the Events below, and calls the Conversation's and Card's
// methods from its callbacks. Everything here is safe to call from any goroutine; Sink is called from
// the agent's, the cards' and the watcher's goroutines, one call at a time and in order, and must not
// block (the UI hands the event to glib.IdleAdd) nor call back into the Conversation synchronously.
//
// This package must not import gotk3 (checked with go list -deps).
package app

import "strings"

// Event is what a Conversation tells the UI. The concrete types are below; a UI switches on them.
type Event interface{ isEvent() }

// Sink receives a conversation's events.
type Sink func(Event)

// AppEvent is what the App tells the UI about things that belong to no conversation.
type AppEvent interface{ isAppEvent() }

// AppSink receives the App's events.
type AppSink func(AppEvent)

// Icons and CSS classes of notes (GTK icon names of the Adwaita theme; Python's literals).
const (
	IconNote     = "document-open-symbolic"
	IconWarning  = "dialog-warning-symbolic"
	IconError    = "dialog-error-symbolic"
	IconStop     = "media-playback-stop-symbolic"
	IconRun      = "system-run-symbolic"
	IconImage    = "image-x-generic-symbolic"
	IconJob      = "preferences-system-time-symbolic"
	IconModel    = "emblem-synchronizing-symbolic"
	IconHistory  = "document-open-recent-symbolic"
	CSSDim       = "dim"
	CSSError     = "request-error"
	ActionRetry  = "retry"
	ActionModel  = "change-model"
	ActionConfig = "open-settings"
	ActionSwitch = "switch"
)

// Action is a button below a note. Kind "retry" is Conversation.Retry, "switch" is
// App.OpenConversation(Arg); "change-model" (open the header's model menu) and "open-settings" are the
// UI's. Actions work until the next message or the next note with actions (ClearActions).
type Action struct {
	Label, Kind, Arg string
}

// Title: the window's title, "ChemAssistent – <title>" (WindowTitle); Text is the conversation's title
// ("" = none yet).
type Title struct{ Text string }

// WindowTitle is the title of the window for a conversation title.
func WindowTitle(title string) string {
	if title == "" {
		return "ChemAssistent"
	}
	runes := []rune(title)
	if len(runes) > 60 {
		runes = runes[:60]
	}
	return "ChemAssistent – " + string(runes)
}

// UserMessage: show what the user sent (ChatPanel.add_user). Text is what was typed, Selected the
// Explorer selection that went with it.
type UserMessage struct {
	Text        string
	Attachments []string
	Selected    []string
}

// Text is a streamed piece of the answer (append; the UI renders at most every 60 ms).
type Text struct{ Delta string }

// Busy is the chat's status: Busy with a status line ("Working…", "Thinking…", "Writing…", "Looking…",
// "Stopping…", "Running automatically…", ...), or idle. After Busy{false} the UI focuses the input.
type Busy struct {
	Busy   bool
	Status string
}

// Note is a line in the chat with an icon (and buttons).
type Note struct {
	Text, Icon, CSS string
	Actions         []Action
}

// ClearActions removes the buttons of earlier notes (ChatPanel.clear_actions).
type ClearActions struct{}

// ImageNote is view_page's image: a note with the summary and a thumbnail of Data.
type ImageNote struct {
	Summary string
	Data    []byte
	Mime    string
	Path    string
}

// CardAdded: a new card in the conversation. Present: scroll to it (a card
// that waits for the user; an auto-run card does not).
type CardAdded struct {
	Card    CardView
	Present bool
	// Handle is the card itself: the UI calls Run(code) / Reject(reason) / Cancel() on it.
	Handle *Card
}

// CardChanged: the card's state, status or result changed (always the whole view).
type CardChanged struct{ Card CardView }

// Link is one entry of the Links tab (once per URL).
type Link struct {
	Section string // one of LinkSections
	Text    string
	URL     string
	Source  string // "#3 purpose" of the card it came from
}

// LinkAdded: a new link for the Links tab.
type LinkAdded struct{ Link Link }

// Tokens are token counts of one request or a sum (Known false: the agent reports none, e.g. a CLI).
type Tokens struct {
	Input, Output, Cached int
	Known                 bool
}

// SubagentView is a subagent's block in the chat (G14, T38): ID = the parent's delegate_task call id,
// Index its number, Task the task, State SubagentRunning/Done/Failed/Stopped, Status a short line
// ("Writing…", "Waiting for your approval", "Done."), Text what it has written so far, Answer its final
// answer (set when it ended).
type SubagentView struct {
	ID, Task, State, Status, Text, Answer string
	Index                                 int
}

// Subagent states.
const (
	SubagentRunning = "running"
	SubagentDone    = "done"
	SubagentFailed  = "failed"
	SubagentStopped = "stopped"
)

// SubagentStarted: a block for a new subagent (cards with CardView.Subagent == its ID go into it).
type SubagentStarted struct{ Sub SubagentView }

// SubagentChanged: the block's state, status, text or answer changed (always the whole view).
type SubagentChanged struct{ Sub SubagentView }

// UsageChanged (G13, T37): after each chat completion, the last request's tokens and the
// conversation's total (incl. what a continued conversation used before); the UI shows
// "last 3.2k/0.4k · total 12.3k/1.1k".
type UsageChanged struct{ Last, Total Tokens }

// RatingOffer: under the answer that ended a turn, Good/Bad buttons (teaching data on). Value is the
// current rating (0 = none); the UI calls Conversation.Rate(Index, value) on a click.
type RatingOffer struct{ Index, Value int }

// TurnEnded: the answer to a message is complete (Outcome done, error or stopped), after the history
// was saved.
type TurnEnded struct{ Outcome string }

// Replay: a continued conversation: show Replayer.Next() (the end of the conversation); the "Show
// earlier messages (n more)" button calls Next() again and puts the result above.
type Replay struct{ Replayer *Replayer }

// FocusInput: put the cursor into the input.
type FocusInput struct{}

// ModelsView is the content of the header's model menu.
type ModelsView struct {
	Models  []string
	Current string
	// Status is "Could not load the models: ...", "Loading models…" or "".
	Status string
	// Reload: show "Load again" (the load failed).
	Reload bool
}

// ModelSwitched: the conversation's model changed (SetModel); Label is the header's text, "· <model>".
type ModelSwitched struct{ Model, Label string }

// RunModeChanged: the auto-run mode of this conversation.
type RunModeChanged struct{ Mode string }

// JobsMenu is the header's jobs button: hidden without jobs.
type JobsMenu struct {
	Visible bool
	Label   string // "2 running" / "3 jobs"
	Items   []JobItem
}

// JobItem is one job in the menu.
type JobItem struct {
	ID          string
	Label       string // "purpose · state · 3 min"
	NotebookURL string
	// Problem: "Cannot check it: ..." (insensitive entry), "" = none.
	Problem   string
	CanCancel bool // state running
}

// Closed is the last event of a conversation.
type Closed struct{}

func (Title) isEvent()           {}
func (UserMessage) isEvent()     {}
func (Text) isEvent()            {}
func (Busy) isEvent()            {}
func (Note) isEvent()            {}
func (ClearActions) isEvent()    {}
func (ImageNote) isEvent()       {}
func (CardAdded) isEvent()       {}
func (CardChanged) isEvent()     {}
func (LinkAdded) isEvent()       {}
func (UsageChanged) isEvent()    {}
func (SubagentStarted) isEvent() {}
func (SubagentChanged) isEvent() {}
func (RatingOffer) isEvent()     {}
func (TurnEnded) isEvent()       {}
func (Replay) isEvent()          {}
func (FocusInput) isEvent()      {}
func (ModelsView) isEvent()      {}
func (ModelSwitched) isEvent()   {}
func (RunModeChanged) isEvent()  {}
func (JobsMenu) isEvent()        {}
func (Closed) isEvent()          {}

// --- the App's events ----------------------------------------------------------------

// JobNotice: a background job ended; show a desktop notification (libnotify / toast) unless
// InOpenConversation and the window is active. Verb is "finished", "failed" or "stopped".
type JobNotice struct {
	JobID, Conversation, Purpose, Verb string
	InOpenConversation                 bool
}

// MenuItem is an entry of the tray menu below "New conversation".
type MenuItem struct {
	Label        string
	Conversation string // "" = not clickable
	Separator    bool
}

// JobItems: the tray menu's job entries changed (finished jobs to continue, how many run).
type JobItems struct{ Items []MenuItem }

// ModelsLoaded: the model list of the App changed; the conversation's ModelsView follows.
type ModelsLoaded struct{}

func (JobNotice) isAppEvent()    {}
func (JobItems) isAppEvent()     {}
func (ModelsLoaded) isAppEvent() {}

// LinkSections are the sections of the Links tab.
// "Conversation" (G13) holds the conversation's own notebook (local file, JupyterLab copy).
var LinkSections = []string{"Conversation", "Chemotion", "JupyterLab", "Exchange folder"}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return line
}
