package ui

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/appcontrol"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// The settings window (port of settings.py): one tab per topic, Test buttons and Save run in goroutines
// (the keyring may wait for an unlock prompt, the network for a server), the form logic is in
// package settingsform.

// SettingsOptions connect the window with the rest of the program.
type SettingsOptions struct {
	// OnClosed runs when the window is gone (the standalone settings quit the main loop).
	OnClosed func()
	// OpenURL opens a link (default: the system's viewer through GTK).
	OpenURL func(url string)
	// OnSaved runs on the main loop after a successful save, with the saved values (the program
	// registers the global hotkey there); it returns a problem text to show, or "".
	OnSaved func(v *settingsform.Values) string
	// Confirm asks a question with a destructive answer (nil: a modal GTK dialog).
	Confirm func(title, detail string) bool
	// ChooseFolder asks for the export folder ("" = cancelled; nil: a GTK file chooser).
	ChooseFolder func() string
	// Install installs a release (nil: settingsform.Install on the Jupyter server).
	Install func(ctx context.Context, o settingsform.InstallOptions) (bool, string)
	// ServerVersion reads the ELN version (nil: settingsform.ServerVersion).
	ServerVersion func(ctx context.Context, url string, verifyTLS bool) (string, string)
	// ListTags lists the released chemotionapi versions (nil: the GitHub API through apiversions).
	ListTags func(ctx context.Context, githubToken string) ([]string, error)
	// App starts, stops and checks the installed app (nil: appcontrol.New(): systemd on Linux, the PID
	// file on Windows). Tests pass a fake: nothing real is started then.
	App AppControl
	// NoStartup skips the model loading and the release listing at open (tests).
	NoStartup bool
}

// AppControl is what the "Start app"/"Stop app" button needs (package appcontrol).
type AppControl interface {
	IsRunning() bool
	Start() error
	Stop() error
}

// SettingsWindow is the settings.
type SettingsWindow struct {
	win  *gtk.Window
	opts SettingsOptions
	// parent is the window the settings are transient for, unparent its "unrealize" handler.
	parent   *gtk.Window
	unparent glib.SignalHandle

	raw   *config.RawConfig
	data  *config.Map
	vals  *settingsform.Values // agent values, current agent; the rest is read from the widgets
	mcp   *settingsform.MCPList
	stamp config.Stamp

	closed        bool
	keyringFailed bool
	testing       bool
	saving        bool
	notebook      *gtk.Notebook
	status        *gtk.Label
	saveButton    *gtk.Button
	svcButton     *gtk.Button

	// Chemotion
	url, user, password, chemotionToken *gtk.Entry
	useKeyring, verifyTLS               *gtk.Switch
	secretNote                          *gtk.Label
	noteRequest                         int
	testButton                          *gtk.Button
	versionRow                          *versionRow

	// AI agent
	agentCombo      *gtk.ComboBoxText
	agentRows       map[settingsform.AgentField][]gtk.IWidget
	aiURL           *gtk.ComboBoxText
	aiToken         *gtk.Entry
	command         *gtk.Entry
	checkButton     *gtk.Button
	aiModel         *ModelEntry
	modelsButton    *gtk.Button
	aiNote, aiWarn  *gtk.Label
	loadingModels   bool
	checkingCommand bool
	agentFilling    bool
	modelsRequestID int

	// JupyterLab, Running code
	jupyterURL, jupyterToken, jupyterPassword, jupyterFolder *gtk.Entry
	jupyterVerifyTLS                                         *gtk.Switch
	jupyterTestButton                                        *gtk.Button
	jupyterNote                                              *gtk.Label
	testingJupyter                                           bool
	autoRun                                                  *gtk.ComboBoxText
	spins                                                    map[string]*gtk.SpinButton

	// MCP
	mcpBox       *gtk.ListBox
	mcpNote      *gtk.Label
	dialogHook   func(*gtk.Dialog, *gtk.ComboBoxText) // tests: runs after the MCP dialog is shown
	mcpJSON      *gtk.TextView
	mcpJSONError *gtk.Label

	// General, Developer, Lessons
	hotkey                       *gtk.Entry
	historyAccess, trainingData  *gtk.Switch
	extendedTools                *gtk.Switch
	clearHistory                 *gtk.Button
	historyNote, trainingNote    *gtk.Label
	exportButton, deleteTraining *gtk.Button
	developer                    *gtk.Switch
	githubToken                  *gtk.Entry
	lessonsView                  *gtk.TextView
	lessonsText                  string

	wg sync.WaitGroup // goroutines the tests wait for
}

// NewSettingsWindow builds the window; the caller shows it (ShowAll/Present).
func NewSettingsWindow(opts SettingsOptions) (*SettingsWindow, error) {
	config.LimitMainThreadWait(config.MainThreadKeyringWait) // a locked keyring must not keep the window from opening
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return nil, err
	}
	if opts.App == nil { // here, not lazily: the button's goroutines would race on it
		opts.App = appcontrol.New()
	}
	s := &SettingsWindow{win: win, opts: opts, agentRows: map[settingsform.AgentField][]gtk.IWidget{}, spins: map[string]*gtk.SpinButton{}}
	if s.opts.OpenURL == nil {
		s.opts.OpenURL = func(u string) {
			if err := gtkx.ShowURI(u); err != nil {
				s.setStatus("Could not open " + u + ": " + err.Error())
			}
		}
	}
	win.SetTitle("ChemAssistent Settings")
	win.SetBorderWidth(18)
	win.SetDefaultSize(560, -1)
	if png, err := AppIconPNG(64); err == nil {
		if pb := pixbufFromPNG(png); pb != nil {
			win.SetIcon(pb)
		}
	}
	win.Connect("destroy", func() {
		s.closed = true
		if s.opts.OnClosed != nil {
			s.opts.OnClosed()
		}
	})

	s.raw = config.ReadRawConfig(config.Options{MainThread: true})
	s.data = s.raw.Map
	s.stamp = config.FileStamp()
	s.vals = settingsform.FromData(s.data)
	s.mcp = settingsform.NewMCPList(s.vals.MCP)
	// The secret fields are empty then; recoverSecrets must read them before a save.
	s.keyringFailed = s.raw.KeyringProblem != ""

	s.notebook, _ = gtk.NotebookNew()
	s.buildChemotion()
	s.buildAI()
	s.buildJupyter()
	s.buildRunning()
	s.buildMCP()
	s.buildGeneral()
	s.buildDeveloper()
	s.buildLessons()
	s.checkSecretCoverage()

	s.status = newLabel(paths.ConfigFile(), "dim-label", true, true)
	s.status.SetMaxWidthChars(60)
	if s.keyringFailed {
		s.status.SetText(settingsform.KeyringReadText(s.raw.KeyringProblem))
	}
	closeButton, _ := gtk.ButtonNewWithLabel("Close")
	closeButton.Connect("clicked", func() { s.win.Destroy() })
	s.saveButton, _ = gtk.ButtonNewWithLabel("Save")
	addClass(s.saveButton, "suggested-action")
	s.saveButton.Connect("clicked", func() { s.onSave() })
	s.svcButton, _ = gtk.ButtonNewWithLabel("Start app")
	s.svcButton.SetTooltipText(settingsform.ServiceTip)
	s.svcButton.Connect("clicked", func() { s.onServiceToggle() })

	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	buttons.PackStart(s.svcButton, false, false, 0)
	buttons.PackEnd(s.saveButton, false, false, 0)
	buttons.PackEnd(closeButton, false, false, 0)
	box := newBox(gtk.ORIENTATION_VERTICAL, 16)
	box.PackStart(s.notebook, true, true, 0)
	box.PackStart(s.status, false, false, 0)
	box.PackStart(buttons, false, false, 0)
	win.Add(box)

	s.updateServiceButton()
	if !s.opts.NoStartup {
		s.startup()
	}
	return s, nil
}

// startup does what __init__'s tail did: list the releases, read the server's version, load the models
// (or check the CLI command).
func (s *SettingsWindow) startup() {
	s.versionRow.start()
	agent := s.vals.Agent
	switch {
	case isCLIAgent(agent):
		s.checkCommand()
	case !settingsform.HasField(agent, settingsform.FieldToken) || config.AgentToken(s.data, agent) != "":
		s.loadModels()
	}
}

func isCLIAgent(agent string) bool {
	for _, a := range config.CLIAgents {
		if a == agent {
			return true
		}
	}
	return false
}

// GtkWindow is the underlying window.
func (s *SettingsWindow) GtkWindow() *gtk.Window { return s.win }

// Show presents the window.
func (s *SettingsWindow) Show() {
	s.win.ShowAll()
	s.showAgent() // ShowAll must not show the rows of other agents
	s.versionRow.refresh()
	PresentWindow(s.win)
}

// Raise brings the window in front of the others (opening it again). parent is the ChemAssistent
// window it was opened from (the keep-above prompt or the main window; nil = none): the settings are
// transient for it, so the window manager keeps them above it.
func (s *SettingsWindow) Raise(parent *gtk.Window) {
	s.SetParent(parent)
	PresentWindow(s.win)
}

// SetParent makes the window transient for parent (nil: for none). Call before Show. A minimized
// parent is no parent: the window manager hides the transients of a minimized window, so the settings
// opened from the top bar while the main window is minimized would not appear.
func (s *SettingsWindow) SetParent(parent *gtk.Window) {
	if s.parent != nil {
		s.parent.HandlerDisconnect(s.unparent)
		s.parent = nil
	}
	if parent == nil || parent.Native() == s.win.Native() || parentIconified(parent) {
		s.win.SetTransientFor(nil) // an untyped nil: a nil *gtk.Window in the interface would crash
		return
	}
	s.win.SetTransientFor(parent)
	s.parent = parent
	// Let go before the parent's native window is gone: on Windows a transient window is owned by its
	// parent's HWND, and Win32 destroys owned windows with their owner (closing the prompt would close
	// the settings and lose their edits).
	s.unparent = parent.Connect("unrealize", func() {
		if s.parent != nil && s.parent.Native() == parent.Native() {
			s.parent = nil
			if !s.closed {
				s.win.SetTransientFor(nil)
			}
		}
	})
}

// parentIconified reports whether parent is minimized (false while it is not realized).
func parentIconified(parent *gtk.Window) bool {
	gw, err := parent.GetWindow()
	return err == nil && gtkx.Iconified(gw)
}

// Closed reports whether the window was destroyed.
func (s *SettingsWindow) Closed() bool { return s.closed }

// Screenshot writes the window as PNG.
func (s *SettingsWindow) Screenshot(path string) error {
	gw, err := s.win.GetWindow()
	if err != nil {
		return err
	}
	return gtkx.WindowPNG(gw, path)
}

// ShowTab switches to the tab with this title.
func (s *SettingsWindow) ShowTab(title string) bool {
	for i := 0; i < s.notebook.GetNPages(); i++ {
		page, _ := s.notebook.GetNthPage(i)
		if label, err := s.notebook.GetTabLabelText(page); err == nil && label == title {
			s.notebook.SetCurrentPage(i)
			return true
		}
	}
	return false
}

// Wait blocks until the goroutines the window started have finished (tests; pump the main loop too).
func (s *SettingsWindow) Wait() { s.wg.Wait() }

// goBackground runs fn in a goroutine; its result goes through Run to the main loop.
func (s *SettingsWindow) goBackground(fn func()) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Printf("settings: %v", r)
			}
		}()
		fn()
	}()
}

// onMain runs fn on the main loop unless the window is gone.
func (s *SettingsWindow) onMain(fn func()) {
	Run(func() {
		if !s.closed {
			fn()
		}
	})
}

// --- Start/Stop app (settings._update_service_button, _on_service_toggle) ---------------------------

func (s *SettingsWindow) appControl() AppControl { return s.opts.App }

// updateServiceButton sets "Stop app"/"Start app" from the app's state; systemctl may take a moment,
// so it is asked off the main loop (the label says "Start app" until the answer is there).
func (s *SettingsWindow) updateServiceButton() {
	s.goBackground(func() {
		running := s.appControl().IsRunning()
		s.onMain(func() { s.setServiceLabel(running) })
	})
}

func (s *SettingsWindow) setServiceLabel(running bool) {
	if running {
		s.svcButton.SetLabel("Stop app")
	} else {
		s.svcButton.SetLabel("Start app")
	}
	s.svcButton.SetSensitive(true)
}

// onServiceToggle stops the running app or starts it (in the background: a start waits for the unit).
func (s *SettingsWindow) onServiceToggle() {
	s.svcButton.SetSensitive(false)
	s.goBackground(func() {
		control := s.appControl()
		stop := control.IsRunning()
		var err error
		if stop {
			err = control.Stop()
		} else {
			err = control.Start()
		}
		running := control.IsRunning()
		s.onMain(func() {
			switch {
			case err != nil && stop:
				s.setStatus(fmt.Sprintf("Could not stop the app: %v", err))
			case err != nil:
				s.setStatus(fmt.Sprintf("Could not start the app: %v", err))
			case stop:
				s.setStatus("App stopped (it starts again at next login).")
			default:
				s.setStatus("App started.")
			}
			s.setServiceLabel(running)
		})
	})
}

func (s *SettingsWindow) setStatus(text string) { s.status.SetText(text) }

// Status is the status line's text.
func (s *SettingsWindow) Status() string { t, _ := s.status.GetText(); return t }

// --- widgets --------------------------------------------------------------------------------------

// page adds a tab with a form grid; intro goes into its first row.
func (s *SettingsWindow) page(title, intro string) *gtk.Grid {
	grid, _ := gtk.GridNew()
	grid.SetColumnSpacing(12)
	grid.SetRowSpacing(10)
	grid.SetBorderWidth(14)
	if intro != "" {
		note := newLabel(intro, "dim-label", true, false)
		note.SetMaxWidthChars(60)
		grid.Attach(note, 0, 0, 2, 1)
	}
	label, _ := gtk.LabelNew(title)
	s.notebook.AppendPage(grid, label)
	return grid
}

func addRow(grid *gtk.Grid, row int, text string, widget gtk.IWidget) (int, *gtk.Label) {
	label, _ := gtk.LabelNew(text)
	label.SetXAlign(0)
	grid.Attach(label, 0, row, 1, 1)
	widget.ToWidget().SetHExpand(true)
	grid.Attach(widget, 1, row, 1, 1)
	return row + 1, label
}

func noteLabel(text string) *gtk.Label {
	l := newLabel(text, "dim-label", true, false)
	l.SetMaxWidthChars(60)
	return l
}

func newEntry(text, placeholder string) *gtk.Entry {
	e, _ := gtk.EntryNew()
	e.SetHExpand(true)
	e.SetPlaceholderText(placeholder)
	e.SetText(text)
	return e
}

// secretEntry is a password field with a "show or hide" icon.
func secretEntry(text string) *gtk.Entry {
	e, _ := gtk.EntryNew()
	e.SetHExpand(true)
	e.SetVisibility(false)
	e.SetInputPurpose(gtk.INPUT_PURPOSE_PASSWORD)
	e.SetIconFromIconName(gtk.ENTRY_ICON_SECONDARY, "view-reveal-symbolic")
	e.SetIconTooltipText(gtk.ENTRY_ICON_SECONDARY, "Show or hide")
	e.Connect("icon-press", func() { e.SetVisibility(!e.GetVisibility()) })
	e.SetText(text)
	return e
}

func newSwitch(active bool) *gtk.Switch {
	sw, _ := gtk.SwitchNew()
	sw.SetHAlign(gtk.ALIGN_START)
	sw.SetActive(active)
	return sw
}

func entryText(e *gtk.Entry) string { t, _ := e.GetText(); return t }

func textViewText(v *gtk.TextView) string {
	b, _ := v.GetBuffer()
	return bufferText(b)
}

func bufferText(b *gtk.TextBuffer) string {
	start, end := b.GetBounds()
	t, _ := b.GetText(start, end, false)
	return t
}

func scrolledIn(child gtk.IWidget, minHeight int) *gtk.ScrolledWindow {
	sc, _ := gtk.ScrolledWindowNew(nil, nil)
	sc.SetShadowType(gtk.SHADOW_IN)
	sc.SetHExpand(true)
	sc.SetVExpand(true)
	sc.SetMinContentHeight(minHeight)
	sc.Add(child)
	return sc
}

func newButton(label, tooltip string, onClick func()) *gtk.Button {
	b, _ := gtk.ButtonNewWithLabel(label)
	if tooltip != "" {
		b.SetTooltipText(tooltip)
	}
	if onClick != nil {
		b.Connect("clicked", func() { onClick() })
	}
	return b
}

// asEntry reads or writes the text of a ComboBoxText's entry (gotk3 cannot cast the child to an Entry).
func comboEntryText(c *gtk.ComboBoxText) string {
	child, err := c.GetChild()
	if err != nil {
		return ""
	}
	v, err := child.ToWidget().GetProperty("text")
	if err != nil {
		return ""
	}
	t, _ := v.(string)
	return t
}

func setComboEntryText(c *gtk.ComboBoxText, text string) {
	if child, err := c.GetChild(); err == nil {
		_ = child.ToWidget().SetProperty("text", text)
	}
}

func setComboEntryPlaceholder(c *gtk.ComboBoxText, text string) {
	if child, err := c.GetChild(); err == nil {
		_ = child.ToWidget().SetProperty("placeholder-text", text)
	}
}

// --- confirm / dialogs ----------------------------------------------------------------------------

func (s *SettingsWindow) confirm(title, detail string) bool {
	if s.opts.Confirm != nil {
		return s.opts.Confirm(title, detail)
	}
	dialog := gtk.MessageDialogNew(s.win, gtk.DIALOG_MODAL, gtk.MESSAGE_QUESTION, gtk.BUTTONS_NONE, "%s", title)
	dialog.FormatSecondaryText("%s", detail)
	dialog.AddButton("Cancel", gtk.RESPONSE_CANCEL)
	del, _ := dialog.AddButton("Delete", gtk.RESPONSE_ACCEPT)
	addClass(del, "destructive-action")
	answer := dialog.Run()
	dialog.Destroy()
	return answer == gtk.RESPONSE_ACCEPT
}

func (s *SettingsWindow) chooseFolder(title, accept string) string {
	if s.opts.ChooseFolder != nil {
		return s.opts.ChooseFolder()
	}
	chooser, err := gtk.FileChooserNativeDialogNew(title, s.win, gtk.FILE_CHOOSER_ACTION_SELECT_FOLDER, accept, "Cancel")
	if err != nil {
		return ""
	}
	defer chooser.Destroy()
	if chooser.Run() != int(gtk.RESPONSE_ACCEPT) {
		return ""
	}
	return chooser.GetFilename()
}

// --- Chemotion tab --------------------------------------------------------------------------------

func (s *SettingsWindow) buildChemotion() {
	grid, row := s.page("Chemotion", ""), 0
	s.url = newEntry(s.data.Str("url"), config.ExampleURL)
	row, _ = addRow(grid, row, "Chemotion URL", s.url)
	s.user = newEntry(s.data.Str("user"), "Abbreviation or e-mail")
	row, _ = addRow(grid, row, "User", s.user)
	s.password = secretEntry(s.data.Str("password"))
	row, _ = addRow(grid, row, "Password", s.password)
	if envSet(config.PasswordEnv) {
		grid.Attach(noteLabel(settingsform.PasswordEnvNote), 1, row, 1, 1)
		row++
	}
	// The ELN API token (chemtoken_…): tried first; user and password are then only the fallback.
	s.chemotionToken = secretEntry(s.data.Str("chemotion_token"))
	s.chemotionToken.SetPlaceholderText("Optional: chemtoken_… (used before user and password)")
	row, _ = addRow(grid, row, "API token", s.chemotionToken)
	grid.Attach(noteLabel(settingsform.TokenNote), 1, row, 1, 1)
	row++

	// Passwords and tokens of all tabs (config.SecretKeys).
	s.useKeyring = newSwitch(config.UsesKeyring(s.data))
	s.useKeyring.SetTooltipText("Off: all passwords and tokens are saved in plain text in " + paths.ConfigFile() +
		" (readable only by you), and removed from the keyring.")
	s.useKeyring.Connect("notify::active", func() { s.updateSecretNote() })
	row, _ = addRow(grid, row, "Use the system keyring", s.useKeyring)
	s.secretNote = newLabel("", "dim-label", true, true)
	s.secretNote.SetMaxWidthChars(60)
	grid.Attach(s.secretNote, 1, row, 1, 1)
	row++
	s.updateSecretNote()

	s.verifyTLS = newSwitch(s.data.BoolDefault("verify_tls", true))
	row, _ = addRow(grid, row, "Verify TLS certificate", s.verifyTLS)
	s.testButton = newButton("Test connection", "Log in to Chemotion with these settings", s.onTest)
	s.testButton.SetHAlign(gtk.ALIGN_START)
	grid.Attach(s.testButton, 1, row, 1, 1)
	row++

	s.versionRow = newVersionRow(s, grid, row)
	s.url.Connect("changed", func() { s.versionRow.scheduleDetect() })
}

func envGet(name string) string { return os.Getenv(name) }

func envSet(name string) bool { return envGet(name) != "" }

// updateSecretNote shows where the secrets are saved; the keyring may be probed (D-Bus), so a goroutine.
func (s *SettingsWindow) updateSecretNote() {
	s.noteRequest++
	request, use := s.noteRequest, s.useKeyring.GetActive()
	s.secretNote.SetText("Passwords and tokens are saved in: …")
	s.goBackground(func() {
		text := settingsform.StorageNote(use)
		s.onMain(func() {
			if request == s.noteRequest { // not the answer to an earlier toggle
				s.secretNote.SetText(text)
			}
		})
	})
}

func (s *SettingsWindow) onTest() {
	if s.testing {
		return
	}
	v := s.collect()
	problem := config.ConfigProblem(v.Merged(s.data))
	if problem != "" {
		s.setStatus(problem)
		return
	}
	password := v.Password
	if env := envGet(config.PasswordEnv); env != "" {
		password = env
	}
	s.testing = true
	s.testButton.SetSensitive(false)
	s.setStatus("Connecting...")
	url, user, token, verify := v.URL, v.User, v.ChemotionToken, v.VerifyTLS
	s.goBackground(func() {
		text := settingsform.TestChemotion(context.Background(), url, user, password, token, verify)
		s.onMain(func() {
			s.testing = false
			s.testButton.SetSensitive(true)
			s.setStatus(text)
			if strings.HasPrefix(text, "Connection OK") {
				s.versionRow.detect()
			}
		})
	})
}

// --- values ---------------------------------------------------------------------------------------

// collect reads the widgets into the form's values (_form_values).
func (s *SettingsWindow) collect() *settingsform.Values {
	v := s.vals
	v.URL, v.User, v.Password = entryText(s.url), entryText(s.user), entryText(s.password)
	v.ChemotionToken = entryText(s.chemotionToken)
	v.VerifyTLS = s.verifyTLS.GetActive()
	v.UseKeyring = s.useKeyring.GetActive()
	v.Hotkey = entryText(s.hotkey)
	v.JupyterURL, v.JupyterToken = entryText(s.jupyterURL), entryText(s.jupyterToken)
	v.JupyterPassword, v.JupyterFolder = entryText(s.jupyterPassword), entryText(s.jupyterFolder)
	v.JupyterVerifyTLS = s.jupyterVerifyTLS.GetActive()
	v.DeveloperMode = s.developer.GetActive()
	v.GithubToken = entryText(s.githubToken)
	v.HistoryAccess, v.TrainingData = s.historyAccess.GetActive(), s.trainingData.GetActive()
	v.ChemotionExtendedTools = s.extendedTools.GetActive()
	v.StoreFields(s.agentFields())
	for key, spin := range s.spins {
		v.Numbers[key] = spin.GetValueAsInt()
	}
	v.AutoRun = "off"
	if i := s.autoRun.GetActive(); i >= 0 && i < len(config.AutoRunModes) {
		v.AutoRun = config.AutoRunModes[i]
	}
	v.MCP = append([]config.MCPServer(nil), s.mcp.Servers...)
	v.Normalize()
	return v
}

// Values reads the form (tests, the program).
func (s *SettingsWindow) Values() *settingsform.Values { return s.collect() }

func (s *SettingsWindow) checkSecretCoverage() {
	got := s.vals.Secrets()
	if len(got) != len(config.SecretKeys) {
		log.Printf("settings: the form covers %d of %d secrets", len(got), len(config.SecretKeys))
	}
}

func (s *SettingsWindow) setEntryFrom(v *settingsform.Values) {
	s.password.SetText(v.Password)
	s.chemotionToken.SetText(v.ChemotionToken)
	s.jupyterToken.SetText(v.JupyterToken)
	s.jupyterPassword.SetText(v.JupyterPassword)
	s.githubToken.SetText(v.GithubToken)
	s.aiToken.SetText(v.Fields().Token)
}

// --- save -----------------------------------------------------------------------------------------

func (s *SettingsWindow) onSave() {
	if s.saving {
		return
	}
	if s.keyringFailed {
		s.saving = true
		s.saveButton.SetSensitive(false)
		s.setStatus("Reading the passwords and tokens from the keyring...")
		s.goBackground(func() {
			raw := config.ReadRawConfig(config.Options{Retry: true})
			s.onMain(func() {
				s.saving = false
				s.saveButton.SetSensitive(true)
				v := s.collect()
				if problem := v.RecoverSecrets(raw); problem != "" {
					s.setStatus(problem)
					return
				}
				s.setEntryFrom(v)
				s.keyringFailed = false
				s.save()
			})
		})
		return
	}
	s.save()
}

func (s *SettingsWindow) save() {
	if s.saving {
		return
	}
	s.mergeMCP()
	v := s.collect()
	if v.Hotkey != "" {
		if key, _ := gtk.AcceleratorParse(v.Hotkey); key == 0 {
			s.setStatus("“" + v.Hotkey + "” is not a key: write it like <Control>space or <Super>c.")
			return
		}
	}
	// Update the map that was read, so keys unknown to this form are kept.
	data := v.Merged(s.data)
	s.data = data
	s.jupyterURL.SetText(v.JupyterURL)
	s.jupyterToken.SetText(v.JupyterToken)
	// Storing in the keyring may wait for an unlock prompt, or for another program's save: not on the
	// main loop. A save finishes after the window was closed.
	s.saving = true
	s.saveButton.SetSensitive(false)
	s.setStatus("Saving...")
	toSave := data.Clone()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		err := config.SaveRawConfig(toSave)
		Run(func() { s.saveDone(v, toSave, err) })
	}()
}

func (s *SettingsWindow) saveDone(v *settingsform.Values, saved *config.Map, err error) {
	if s.closed {
		return
	}
	s.saving = false
	s.saveButton.SetSensitive(true)
	if err != nil {
		s.setStatus("Could not save: " + err.Error())
		return
	}
	s.stamp = config.FileStamp()
	problem := s.saveLessons()
	if problem == "" {
		problem = settingsform.SaveProblem(saved)
	}
	if s.opts.OnSaved != nil {
		if p := s.opts.OnSaved(v); p != "" {
			problem = p
		}
	}
	// The app reads the config at the start of every conversation.
	s.setStatus(settingsform.SavedText(problem))
}

// mergeMCP keeps the servers the assistant saved while this window was open.
func (s *SettingsWindow) mergeMCP() {
	saved := config.MCPServers(config.ReadRawConfig(config.Options{NoSecrets: true}).Map)
	if s.mcp.MergeSaved(saved) {
		s.fillMCPList()
	}
}

func trimSpace(s string) string { return strings.TrimSpace(s) }

func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func setMargin(w gtk.IWidget, n int) {
	widget := w.ToWidget()
	widget.SetMarginTop(n)
	widget.SetMarginBottom(n)
	widget.SetMarginStart(n)
	widget.SetMarginEnd(n)
}
