package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
)

// The GTK tests run only with CHEMASSISTENT_GTK_TESTS=1, under xvfb-run. GDK would pick Wayland (and open
// windows on a real desktop) when WAYLAND_DISPLAY is set, so the tests force X11 here, before any
// gtk.Init.
func init() {
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") != "" {
		os.Setenv("GDK_BACKEND", "x11")
		os.Unsetenv("WAYLAND_DISPLAY")
		// Never the desktop's own X display (GNOME's XWayland is :0 or :1; xvfb-run starts at :99):
		// a test window there shows up in front of the user. CHEMASSISTENT_GTK_DESKTOP=1 allows it.
		switch strings.SplitN(os.Getenv("DISPLAY"), ".", 2)[0] {
		case "", ":0", ":1":
			if os.Getenv("CHEMASSISTENT_GTK_DESKTOP") != "1" {
				panic("the GTK tests run only under xvfb-run (DISPLAY=" + os.Getenv("DISPLAY") + ")")
			}
		}
	}
}

var gtkOnce sync.Once

func gtkTest(t *testing.T) {
	t.Helper()
	if os.Getenv("CHEMASSISTENT_GTK_TESTS") == "" {
		t.Skip("set CHEMASSISTENT_GTK_TESTS=1 with a virtual display (xvfb-run)")
	}
	gtkOnce.Do(func() {
		gtk.Init(nil)
		if err := ApplyTheme(); err != nil {
			t.Fatal(err)
		}
	})
}

// pumpUntil runs the main loop until cond holds (or fails after 15 s).
func pumpUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func pumpFor(d time.Duration) {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		for gtk.EventsPending() {
			gtk.MainIteration()
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type testWindow struct {
	*Window
	env    *fakeapp.Env
	root   string
	closed int
}

func newTestWindow(t *testing.T, script ...fakeai.Turn) *testWindow {
	t.Helper()
	gtkTest(t)
	root := t.TempDir()
	env, err := fakeapp.New(root, t.Setenv, script...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(env.Close)
	tw := &testWindow{env: env, root: root}
	w, err := NewWindow(env.App, Options{
		OnClosed: func(*Window) { tw.closed++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	tw.Window = w
	t.Cleanup(func() {
		if !w.Closed() {
			w.Close()
		}
	})
	return tw
}

// open shows the prompt and lets GTK realize it (key events need a realized widget).
func (tw *testWindow) open() {
	tw.OpenPrompt()
	pumpFor(150 * time.Millisecond)
}

// enter is Enter in the prompt's entry (GTK turns the key into "activate"; without a window manager the
// entry has no focus, so the test emits the signal).
func (tw *testWindow) enter() { tw.entry.Emit("activate", glib.TYPE_NONE) }

func (tw *testWindow) idle(t *testing.T) {
	t.Helper()
	pumpUntil(t, "the turn to end", func() bool {
		return tw.Chat() != nil && !tw.Chat().Busy() && tw.Conversation() != nil && !tw.Conversation().Working()
	})
	pumpFor(150 * time.Millisecond) // the last events and the 60 ms render
}

func TestPromptEscapeCloses(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	if tw.Expanded() || tw.Closed() {
		t.Fatal("the prompt must not be expanded")
	}
	if gtkx.PressKey(tw.GtkWindow(), gdk.KEY_Escape, 0) != 1 {
		t.Error("Escape must be handled")
	}
	if !tw.Closed() || tw.closed != 1 {
		t.Errorf("closed=%v callbacks=%d", tw.Closed(), tw.closed)
	}
}

func TestPromptShowsRecentAndHint(t *testing.T) {
	tw := newTestWindow(t)
	if err := tw.env.SeedHistory("aaaa1111", "Which samples are in Main Test?", "q", "a"); err != nil {
		t.Fatal(err)
	}
	tw.OpenPrompt()
	pumpFor(50 * time.Millisecond)
	if len(tw.recentRows) != 1 || !tw.recent.GetVisible() {
		t.Fatalf("recent rows %d", len(tw.recentRows))
	}
	if txt, _ := tw.hint.GetText(); !strings.Contains(txt, "Enter starts the assistant") || !strings.Contains(txt, "Model: model-a") {
		t.Errorf("hint %q", txt)
	}
	tw.forget("aaaa1111")
	if len(tw.recentRows) != 0 || tw.recent.GetVisible() {
		t.Error("the deleted conversation is still listed")
	}
}

func TestEmptyEnterStartsAnEmptyConversation(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.enter()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	if tw.Chat() == nil || tw.Conversation() == nil {
		t.Fatal("no conversation")
	}
	pumpFor(300 * time.Millisecond)
	if len(tw.env.AI.Requests()) != 0 {
		t.Error("an empty conversation must send nothing")
	}
	if tw.GtkWindow().GetSkipTaskbarHint() {
		t.Error("skip-taskbar must be dropped")
	}
	w, h := tw.GtkWindow().GetSize()
	if a := workArea(); w < a.GetWidth()*9/10 || h < a.GetHeight()*9/10 {
		t.Errorf("window %dx%d did not grow to %dx%d", w, h, a.GetWidth(), a.GetHeight())
	}
	// Escape with an idle agent does nothing in the conversation.
	if gtkx.PressKey(tw.GtkWindow(), gdk.KEY_Escape, 0) == 1 || tw.Closed() {
		t.Error("Escape must not close the conversation")
	}
}

func TestEnterSendsTheFirstMessage(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Content: "There are **3** samples."})
	tw.open()
	tw.SetPromptText("Which samples are in Main Test?")
	tw.enter()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.idle(t)
	if got := tw.Chat().AnswerText(); got != "There are **3** samples." {
		t.Errorf("answer %q", got)
	}
	reqs := tw.env.AI.Requests()
	if len(reqs) != 1 || !strings.Contains(toJSON(reqs[0]), "Which samples are in Main Test?") {
		t.Errorf("requests %v", reqs)
	}
	if title, _ := tw.GtkWindow().GetTitle(); title != "ChemAssistent – Which samples are in Main Test?" {
		t.Errorf("title %q", title)
	}
	// sending again from the chat goes through the conversation
	tw.env.AI.ScriptNext(fakeai.Turn{Content: "ok"})
	tw.Chat().SetInputText("and again")
	gtkx.PressKey(tw.Chat().input, gdk.KEY_Return, 0)
	tw.idle(t)
	if got := tw.Chat().AnswerText(); got != "ok" {
		t.Errorf("second answer %q", got)
	}
}

func TestGrowThenShowSaved(t *testing.T) {
	tw := newTestWindow(t)
	if err := tw.env.SeedHistory("bbbb2222", "An old chat", "First question", "First answer", "Second question", "Second answer"); err != nil {
		t.Fatal(err)
	}
	tw.OpenPrompt()
	pumpFor(50 * time.Millisecond)
	tw.Resume("bbbb2222")
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	if !tw.Active().loading {
		t.Error("a continued conversation is 'loading' until the window has grown")
	}
	pumpUntil(t, "ShowSaved", func() bool { return !tw.Active().loading && !tw.Chat().Busy() })
	pumpFor(200 * time.Millisecond)
	w, _ := tw.GtkWindow().GetSize()
	if a := workArea(); w < a.GetWidth()*9/10 {
		t.Errorf("replayed before the window grew: width %d of %d", w, a.GetWidth())
	}
	if n := childCount(tw.Chat().list); n < 5 { // 4 messages + the "Continued" note
		t.Errorf("replayed %d widgets", n)
	}
	if title, _ := tw.GtkWindow().GetTitle(); title != "ChemAssistent – An old chat" {
		t.Errorf("title %q", title)
	}
}

func TestRunModePopoverSwitchesTheMode(t *testing.T) {
	tw := newTestWindow(t)
	tw.OpenPrompt()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	pumpFor(200 * time.Millisecond)
	if tw.hdr.mode != "off" {
		t.Fatalf("mode %q", tw.hdr.mode)
	}
	clickMenuRow(t, tw.hdr.runMode, "Auto-run read-only code")
	pumpUntil(t, "the mode", func() bool { return tw.hdr.mode == "readonly" })
	if tw.Conversation().AutoRun() != "readonly" {
		t.Errorf("conversation mode %q", tw.Conversation().AutoRun())
	}
	if tip, _ := tw.hdr.runMode.GetTooltipText(); !strings.HasPrefix(tip, "Code execution: ") {
		t.Errorf("tooltip %q", tip)
	}
}

func TestModelPopoverSwitchesTheModel(t *testing.T) {
	tw := newTestWindow(t)
	tw.OpenPrompt()
	tw.Submit()
	pumpUntil(t, "the model list", func() bool { return tw.hdr.models.Rows() == 4 })
	if got := tw.hdr.models.VisibleModels(); strings.Join(got, ",") != "gpt-big,model-a,model-b" {
		t.Errorf("only chat models: %v", got)
	}
	tw.hdr.models.SetQuery("mod b")
	if got := tw.hdr.models.VisibleModels(); strings.Join(got, ",") != "model-b" {
		t.Errorf("search: %v", got)
	}
	tw.hdr.models.ChooseFirst() // Enter in the search field
	pumpUntil(t, "the switch", func() bool { return tw.Conversation().Model() == "model-b" })
	pumpUntil(t, "the label", func() bool { l, _ := tw.hdr.modelLabel.GetText(); return l == "· model-b" })
	// "Change model…" opens the popover
	tw.OpenModelMenu()
	pumpFor(200 * time.Millisecond)
	if !tw.hdr.popover.GetVisible() {
		t.Error("the model popover did not open")
	}
}

func TestRetryNoteRepeatsTheRequest(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Status: 500, Message: "boom"})
	tw.OpenPrompt()
	tw.SetPromptText("hello")
	tw.Submit()
	pumpUntil(t, "the error note with Retry", func() bool { return tw.Chat() != nil && len(tw.Chat().actions) > 0 })
	labels := []string{}
	for _, b := range tw.Chat().actions {
		l, _ := b.GetLabel()
		labels = append(labels, l)
	}
	if strings.Join(labels, ",") != "Retry,Change model…" {
		t.Errorf("buttons %v", labels)
	}
	tw.env.AI.ScriptNext(fakeai.Turn{Content: "second try"})
	tw.Chat().actions[0].Clicked()
	pumpUntil(t, "the answer", func() bool { return tw.Chat().AnswerText() == "second try" })
}

// The header's "+" and the tray with the window open: a new tab with the input focused; the first
// conversation stays; each tab has its own conversation and chat, the header follows the selected one.
func TestNewTabsAreConversations(t *testing.T) {
	tw := newTestWindow(t, fakeai.Turn{Content: "first answer"})
	tw.open()
	tw.SetPromptText("first question")
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.idle(t)
	first := tw.Active()
	if len(tw.Tabs()) != 1 || first.Title() != "first question" {
		t.Fatalf("tabs %d, title %q", len(tw.Tabs()), first.Title())
	}
	tw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(tw.Tabs()) == 2 })
	second := tw.Active()
	if second == first || second.Title() != NewConversationTitle || tw.env.App.Current() != second.Conversation() {
		t.Fatalf("the new tab is selected: %v, title %q, app current ok %v", second != first, second.Title(), tw.env.App.Current() == second.Conversation())
	}
	if first.Chat().AnswerText() != "first answer" || second.Chat().AnswerText() != "" {
		t.Error("each tab has its own chat")
	}
	if title, _ := tw.GtkWindow().GetTitle(); title != "ChemAssistent" {
		t.Errorf("window title %q", title)
	}
	if len(tw.env.App.Conversations()) != 2 {
		t.Fatalf("%d open conversations", len(tw.env.App.Conversations()))
	}
	// the header follows the selected tab: the first one's mode
	tw.env.App.SetCurrent(first.Conversation())
	first.Conversation().SetAutoRun("readonly")
	pumpUntil(t, "the first tab's mode", func() bool { tw.SelectTab(first); return tw.hdr.mode == "readonly" })
	tw.SelectTab(second)
	if tw.hdr.mode != "off" || tw.env.App.Current() != second.Conversation() {
		t.Errorf("header mode %q after selecting the second tab", tw.hdr.mode)
	}
	// resuming an open conversation selects its tab instead of opening another
	tw.Resume(first.Conversation().ID())
	if len(tw.Tabs()) != 2 || tw.Active() != first {
		t.Errorf("tabs %d, first selected %v", len(tw.Tabs()), tw.Active() == first)
	}
	// a conversation of the history opens in a third tab
	if err := tw.env.SeedHistory("cccc3333", "An old chat", "Q", "A"); err != nil {
		t.Fatal(err)
	}
	tw.OpenConversation("cccc3333")
	pumpUntil(t, "the third tab", func() bool { return len(tw.Tabs()) == 3 })
	pumpUntil(t, "ShowSaved", func() bool { return !tw.Active().Loading() })
	if tw.Active().Title() != "An old chat" {
		t.Errorf("title %q", tw.Active().Title())
	}
}

func TestClosingTabsAndTheWindow(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	first := tw.Active()
	tw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(tw.Tabs()) == 2 })
	second := tw.Active()
	second.label.close.Clicked() // the tab's close button
	if len(tw.Tabs()) != 1 || tw.Active() != first || !second.Conversation().IsClosed() || first.Conversation().IsClosed() {
		t.Fatalf("tabs %d, first active %v, second closed %v", len(tw.Tabs()), tw.Active() == first, second.Conversation().IsClosed())
	}
	if tw.env.App.Current() != first.Conversation() {
		t.Error("the remaining conversation is the app's current one")
	}
	if tw.Closed() {
		t.Fatal("one tab is left: the window stays")
	}
	tw.NewTab()
	pumpUntil(t, "the tab", func() bool { return len(tw.Tabs()) == 2 })
	third := tw.Active()
	tw.Close() // the window closes every conversation (T32)
	if !tw.Closed() || tw.closed != 1 || !first.Conversation().IsClosed() || !third.Conversation().IsClosed() {
		t.Errorf("closed=%v callbacks=%d", tw.Closed(), tw.closed)
	}
	if len(tw.env.App.Conversations()) != 0 {
		t.Error("no conversation stays open")
	}
}

func TestClosingTheLastTabClosesTheWindow(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	tw.Active().label.close.Clicked()
	if !tw.Closed() || tw.closed != 1 {
		t.Errorf("closed=%v callbacks=%d", tw.Closed(), tw.closed)
	}
}

// A tab shows its conversation's state: the spinner while the agent works, "· n" for waiting cards, the
// title; the window's urgency follows the cards that wait in any tab.
func TestTabLabelShowsBusyAndWaiting(t *testing.T) {
	tw := newTestWindow(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "p", "code": "result = 1"}}}},
		fakeai.Turn{Content: "Done."})
	tw.open()
	tw.SetPromptText("go")
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	first := tw.Active()
	pumpUntil(t, "the card", func() bool { return first.Chat().Card(1) != nil })
	tw.NewTab() // the first tab stays in the background with its waiting card
	pumpUntil(t, "the second tab", func() bool { return len(tw.Tabs()) == 2 })
	if first.Waiting() != 1 || !first.label.badge.GetVisible() || labelText(first.label.badge) != "· 1" {
		t.Fatalf("the background tab shows its waiting card: %d %q", first.Waiting(), labelText(first.label.badge))
	}
	if tw.Active().Waiting() != 0 || tw.Active().label.badge.GetVisible() {
		t.Error("the new tab waits for nothing")
	}
	first.Chat().Card(1).run.Clicked() // confirm it from the background
	pumpUntil(t, "the answer", func() bool { return first.Chat().AnswerText() == "Done." && !first.Chat().Busy() })
	if first.Waiting() != 0 || first.Busy() {
		t.Errorf("waiting %d, busy %v", first.Waiting(), first.Busy())
	}
}

// The Explorer's selection goes to every tab's chip; leaving it out affects that tab only.
func TestSelectionChipIsPerTab(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	first := tw.Active()
	tw.NewTab()
	pumpUntil(t, "the second tab", func() bool { return len(tw.Tabs()) == 2 })
	second := tw.Active()
	tw.explorerSelected([]uilogic.Item{{Text: "sample API-1", Label: "API-1", Icon: "folder-symbolic"}})
	if len(first.Chat().SelectedTexts()) != 1 || len(second.Chat().SelectedTexts()) != 1 {
		t.Fatal("both tabs show the selection")
	}
	second.Chat().leaveOutSelection()
	if len(first.Chat().SelectedTexts()) != 1 || len(second.Chat().SelectedTexts()) != 0 {
		t.Error("leaving it out is per tab")
	}
	// a tab opened later starts with the current selection
	tw.NewTab()
	pumpUntil(t, "the third tab", func() bool { return len(tw.Tabs()) == 3 })
	if len(tw.Active().Chat().SelectedTexts()) != 1 {
		t.Error("a new tab starts with the Explorer's selection")
	}
}

func TestPromptShowsAProblemInsteadOfStarting(t *testing.T) {
	tw := newTestWindow(t)
	if err := os.Remove(filepath.Join(tw.root, "workspace", "CHEMOTION_API.md")); err != nil {
		t.Fatal(err)
	}
	tw.OpenPrompt()
	tw.SetPromptText("hello")
	tw.Submit()
	pumpFor(100 * time.Millisecond)
	if tw.Expanded() {
		t.Fatal("must stay on the prompt")
	}
	if got := tw.PromptError(); !strings.Contains(got, "The Chemotion API reference is missing") || !strings.HasSuffix(got, "Open the settings with the gear button.") {
		t.Errorf("error %q", got)
	}
}

// --- helpers ------------------------------------------------------------------------------------

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func childCount(c interface{ GetChildren() *glib.List }) int {
	n := 0
	c.GetChildren().Foreach(func(any) { n++ })
	return n
}

// widgetsOf lists a container's children.
func widgetsOf(c interface{ GetChildren() *glib.List }) []*gtk.Widget {
	var out []*gtk.Widget
	c.GetChildren().Foreach(func(item any) {
		out = append(out, item.(*gtk.Widget))
	})
	return out
}

// clickMenuRow clicks the row of button's popover menu whose text starts with prefix.
func clickMenuRow(t *testing.T, button *gtk.MenuButton, prefix string) {
	t.Helper()
	pop := button.GetPopover()
	kids := widgetsOf(pop)
	if len(kids) == 0 {
		t.Fatal("the popover is empty")
	}
	box := &gtk.Box{Container: gtk.Container{Widget: *kids[0]}}
	for _, w := range widgetsOf(box) {
		text, err := w.GetProperty("text")
		if err != nil {
			continue
		}
		if s, ok := text.(string); ok && strings.HasPrefix(s, prefix) {
			w.Emit("clicked", glib.TYPE_NONE)
			return
		}
	}
	t.Fatalf("no menu row %q", prefix)
}

// --- more -------------------------------------------------------------------------------------

func TestModelListFilter(t *testing.T) {
	for _, c := range []struct {
		text, query string
		want        bool
	}{{"gpt-4 big", "big gpt", true}, {"gpt-4", "claude", false}, {"X", "", true}, {"Model-A", "model-a", true}} {
		if got := MatchesQuery(c.text, c.query); got != c.want {
			t.Errorf("MatchesQuery(%q, %q) = %v", c.text, c.query, got)
		}
	}
	for model, chat := range map[string]bool{"gpt-4o": true, "text-embedding-3": false, "imagen-3": false, "gemini-live-2": false,
		"whisper-1": false, "claude-opus": true} {
		if IsChatModel(model) != chat {
			t.Errorf("IsChatModel(%q) = %v", model, !chat)
		}
	}
}

func TestCardsAndLinksAreShownInTheChat(t *testing.T) {
	tw := newTestWindow(t,
		fakeai.Turn{ToolCalls: []fakeai.Call{{Name: "execute_python", Arguments: map[string]any{"purpose": "List samples", "code": "result = 1"}}}},
		fakeai.Turn{Content: "Done."})
	tw.open()
	tw.SetPromptText("list")
	tw.Submit()
	pumpUntil(t, "the card", func() bool { return tw.Chat() != nil && tw.Chat().Card(1) != nil })
	card := tw.Chat().Card(1)
	if !card.expander.GetExpanded() || !card.actions.GetVisible() {
		t.Fatal("a card that waits for the user is open and has its buttons")
	}
	if tw.Active().Waiting() != 1 || labelText(tw.Active().label.badge) != "· 1" || !tw.Active().label.badge.GetVisible() {
		t.Fatalf("the tab must say that one card waits: %d %q", tw.Active().Waiting(), labelText(tw.Active().label.badge))
	}
	card.run.Clicked()
	tw.idle(t)
	if tw.Chat().AnswerText() != "Done." {
		t.Errorf("answer %q", tw.Chat().AnswerText())
	}
	if card.state != app.StateDone || !card.resultSet {
		t.Errorf("state %q, result shown %v", card.state, card.resultSet)
	}
	if tw.Active().Waiting() != 0 || tw.Active().label.badge.GetVisible() {
		t.Error("nothing waits any more")
	}
	if tw.Active().links.Count() == 0 || !tw.hdr.linksBtn.GetVisible() {
		t.Errorf("links %d, button shown %v", tw.Active().links.Count(), tw.hdr.linksBtn.GetVisible())
	}
	if l := labelText(tw.hdr.linksLabel); !strings.HasPrefix(l, "Links (") {
		t.Errorf("links label %q", l)
	}
}

func TestJobsMenuEventShowsTheButton(t *testing.T) {
	tw := newTestWindow(t)
	tw.open()
	tw.Submit()
	pumpUntil(t, "the conversation page", func() bool { return tw.Expanded() })
	pumpFor(100 * time.Millisecond)
	if tw.hdr.jobsBtn.GetVisible() {
		t.Fatal("the jobs button must be hidden without jobs")
	}
	tw.Active().handle(app.JobsMenu{Visible: true, Label: "1 running", Items: []app.JobItem{{ID: "j1", Label: "Optimize · running · 2 min", NotebookURL: "http://x", CanCancel: true}}})
	if !tw.hdr.jobsBtn.GetVisible() {
		t.Error("the jobs button must show")
	}
	if l, _ := tw.hdr.jobsLabel.GetText(); l != "1 running" {
		t.Errorf("label %q", l)
	}
	clickMenuRow(t, tw.hdr.jobsBtn, "Cancel the job")
	pumpFor(100 * time.Millisecond) // the job is unknown to the registry: the call must not crash
}
