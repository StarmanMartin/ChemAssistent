package ui

import (
	"context"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

// ModelEntry is an entry for any model id with a button that opens a ModelList of the known models
// (model_picker.py's ModelEntry; the settings' list may come from "Load models").
type ModelEntry struct {
	*gtk.Box
	entry   *gtk.Entry
	button  *gtk.MenuButton
	popover *gtk.Popover
	list    *ModelList
}

// NewModelEntry builds it.
func NewModelEntry() *ModelEntry {
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 0)
	addClass(box, "linked")
	m := &ModelEntry{Box: box}
	m.entry, _ = gtk.EntryNew()
	m.entry.SetHExpand(true)
	box.PackStart(m.entry, true, true, 0)
	m.button, _ = gtk.MenuButtonNew()
	m.button.Add(icon("pan-down-symbolic"))
	m.button.SetTooltipText("Choose from the known models")
	box.PackStart(m.button, false, false, 0)
	m.popover, _ = gtk.PopoverNew(m.button)
	m.list = NewModelList(func(model string) {
		m.popover.Popdown()
		m.entry.SetText(model)
	}, nil, "No models loaded: click “Load models”.")
	m.list.Popover = m.popover
	m.list.SetBorderWidth(6)
	m.list.ShowAll()
	m.popover.Add(m.list)
	m.popover.Connect("show", func() {
		m.list.SetCurrent(m.Text())
		m.list.Prepare(m.button)
	})
	m.button.SetPopover(m.popover)
	return m
}

// SetModels fills the list of known models.
func (m *ModelEntry) SetModels(models []string) { m.list.SetModels(models, m.Text()) }

// Text is the model id typed or chosen (trimmed).
func (m *ModelEntry) Text() string { t, _ := m.entry.GetText(); return trimSpace(t) }

// SetText sets the model id.
func (m *ModelEntry) SetText(text string) { m.entry.SetText(text) }

// SetPlaceholder sets the entry's hint.
func (m *ModelEntry) SetPlaceholder(text string) { m.entry.SetPlaceholderText(text) }

// List is the model list (tests).
func (m *ModelEntry) List() *ModelList { return m.list }

// Entry is the text field (tests).
func (m *ModelEntry) Entry() *gtk.Entry { return m.entry }

// --- AI agent tab -----------------------------------------------------------------------------

func (s *SettingsWindow) buildAI() {
	grid, row := s.page("AI agent", settingsform.AIIntro), 1
	s.agentCombo, _ = gtk.ComboBoxTextNew()
	for _, a := range config.Agents {
		s.agentCombo.AppendText(config.AgentLabels[a])
	}
	for i, a := range config.Agents {
		if a == s.vals.Agent {
			s.agentCombo.SetActive(i)
		}
	}
	s.agentCombo.Connect("changed", func() { s.onAgentChanged() })
	row, _ = addRow(grid, row, "Agent", s.agentCombo)

	// The KI-Toolbox (or Ollama) is offered in the list; any other URL can be typed.
	s.aiURL, _ = gtk.ComboBoxTextNewWithEntry()
	row = s.addAgentRow(grid, row, settingsform.FieldURL, "API URL", s.aiURL)
	s.aiToken = secretEntry("")
	row = s.addAgentRow(grid, row, settingsform.FieldToken, "API token", s.aiToken)
	s.command = newEntry("", "Name on the PATH or full path")
	s.checkButton = newButton("Check", "Run the program with --version", func() { s.checkCommand() })
	cmdRow := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	cmdRow.PackStart(s.command, true, true, 0)
	cmdRow.PackStart(s.checkButton, false, false, 0)
	row = s.addAgentRow(grid, row, settingsform.FieldCommand, "Command", cmdRow)

	// The entry keeps any model id usable, also before the list is loaded; its button opens the known
	// models with a search field.
	s.aiModel = NewModelEntry()
	s.modelsButton = newButton("Load models", "Ask the API for its models (also tests URL and token)", func() { s.loadModels() })
	s.modelsButton.SetNoShowAll(true)
	modelRow := newBox(gtk.ORIENTATION_HORIZONTAL, 6)
	modelRow.PackStart(s.aiModel, true, true, 0)
	modelRow.PackStart(s.modelsButton, false, false, 0)
	row, _ = addRow(grid, row, "Model", modelRow)
	s.aiNote = noteLabel("")
	grid.Attach(s.aiNote, 1, row, 1, 1)
	row++
	s.aiWarn = newLabel("", "", true, false)
	s.aiWarn.SetMaxWidthChars(60)
	s.aiWarn.SetNoShowAll(true) // only showAgent shows it
	grid.Attach(s.aiWarn, 1, row, 1, 1)
	s.showAgent()
}

// addAgentRow adds a row only some agents have; showAgent shows it.
func (s *SettingsWindow) addAgentRow(grid *gtk.Grid, row int, field settingsform.AgentField, text string, w gtk.IWidget) int {
	row, label := addRow(grid, row, text, w)
	for _, item := range []gtk.IWidget{label, w} {
		item.ToWidget().ShowAll() // its children; the row itself only through showAgent
		item.ToWidget().SetNoShowAll(true)
	}
	s.agentRows[field] = []gtk.IWidget{label, w}
	return row
}

func (s *SettingsWindow) agentFields() settingsform.AgentFields {
	return settingsform.AgentFields{
		URL:     trimSpace(comboEntryText(s.aiURL)),
		Token:   trimSpace(entryText(s.aiToken)),
		Command: trimSpace(entryText(s.command)),
		Model:   s.aiModel.Text(),
	}
}

func (s *SettingsWindow) onAgentChanged() {
	active := s.agentCombo.GetActive()
	if active < 0 || active >= len(config.Agents) || config.Agents[active] == s.vals.Agent || s.agentFilling {
		return
	}
	s.vals.SwitchAgent(s.agentFields(), config.Agents[active])
	s.modelsRequestID++ // a model list on its way belongs to the old agent
	s.loadingModels = false
	s.modelsButton.SetSensitive(true)
	s.showAgent()
	w, _ := s.win.GetSize()
	s.win.Resize(w, 1) // shrink to the new fields
	if isCLIAgent(s.vals.Agent) {
		s.checkCommand()
	}
}

// showAgent fills and shows the fields of the chosen agent.
func (s *SettingsWindow) showAgent() {
	agent := s.vals.Agent
	for field, widgets := range s.agentRows {
		for _, w := range widgets {
			w.ToWidget().SetVisible(settingsform.HasField(agent, field))
		}
	}
	f := s.vals.Fields()
	s.aiURL.RemoveAll()
	url := settingsform.AgentURLs[agent]
	if url != "" {
		s.aiURL.AppendText(url)
	}
	setComboEntryPlaceholder(s.aiURL, url)
	setComboEntryText(s.aiURL, f.URL)
	s.aiToken.SetText(f.Token)
	hint := "API key (Bearer token)"
	if env := config.TokenEnvs[agent]; env != "" && envSet(env) {
		hint = "From " + env
	}
	s.aiToken.SetPlaceholderText(hint)
	s.command.SetText(f.Command)
	s.aiModel.SetText(f.Model)
	cli := isCLIAgent(agent)
	var models []string
	if cli {
		for _, m := range config.CLIModels[agent] {
			if m != "" {
				models = append(models, m)
			}
		}
		s.aiModel.SetPlaceholder("Default model of the CLI")
	} else {
		s.aiModel.SetPlaceholder("")
	}
	s.aiModel.SetModels(models)
	s.modelsButton.SetVisible(!cli)
	note := settingsform.AgentNotes[agent]
	if cli && settingsform.CheckCLI == nil {
		note = settingsform.CLINotAvailable + " " + note
	}
	s.aiNote.SetText(note)
	warning := settingsform.AgentWarnings[agent]
	s.aiWarn.SetMarkup(warning)
	s.aiWarn.SetVisible(warning != "")
	s.checkButton.SetSensitive(!s.checkingCommand && (!cli || settingsform.CheckCLI != nil))
	if cli && settingsform.CheckCLI == nil {
		s.checkButton.SetTooltipText("Not available in this version yet")
	} else {
		s.checkButton.SetTooltipText("Run the program with --version")
	}
}

// checkCommand is _check_command: `<command> --version` in a goroutine, the result into the note.
func (s *SettingsWindow) checkCommand() {
	agent := s.vals.Agent
	if !isCLIAgent(agent) || s.checkingCommand {
		return
	}
	if settingsform.CheckCLI == nil {
		s.aiNote.SetText(settingsform.CheckCommand(agent, ""))
		return
	}
	command := trimSpace(entryText(s.command))
	if command == "" {
		s.aiNote.SetText(settingsform.CLICommandMissing(agent))
		return
	}
	s.checkingCommand = true
	s.checkButton.SetSensitive(false)
	s.aiNote.SetText(settingsform.CLIChecking(command))
	s.goBackground(func() {
		text := settingsform.CheckCommand(agent, command)
		s.onMain(func() {
			s.checkingCommand = false
			s.checkButton.SetSensitive(true)
			if agent == s.vals.Agent { // not another agent's note after a switch
				s.aiNote.SetText(text)
			}
		})
	})
}

func (s *SettingsWindow) loadModels() {
	if s.loadingModels {
		return
	}
	agent, f := s.vals.Agent, s.agentFields()
	if isCLIAgent(agent) {
		return
	}
	if f.URL == "" {
		s.aiNote.SetText("Set the API URL first.")
		return
	}
	s.loadingModels = true
	s.modelsButton.SetSensitive(false)
	s.aiNote.SetText("Loading models...")
	s.modelsRequestID++
	request := s.modelsRequestID
	s.goBackground(func() {
		result := settingsform.LoadModels(context.Background(), agent, f)
		s.onMain(func() {
			if request != s.modelsRequestID || agent != s.vals.Agent {
				return // switched to another agent meanwhile
			}
			s.loadingModels = false
			s.modelsButton.SetSensitive(true)
			s.aiModel.SetModels(result.Models)
			s.aiNote.SetText(settingsform.ModelsNote(result, s.aiModel.Text()))
		})
	})
}

// --- JupyterLab tab ---------------------------------------------------------------------------

func (s *SettingsWindow) buildJupyter() {
	grid, row := s.page("JupyterLab", settingsform.JupyterIntro), 1
	s.jupyterURL = newEntry(s.data.Str("jupyter_url"), "Off (e.g. http://localhost:8888/lab?token=…)")
	row, _ = addRow(grid, row, "JupyterLab URL", s.jupyterURL)
	s.jupyterToken = secretEntry(s.data.Str("jupyter_token"))
	s.jupyterToken.SetPlaceholderText("Token (or a password below)")
	row, _ = addRow(grid, row, "Token", s.jupyterToken)
	s.jupyterPassword = secretEntry(s.data.Str("jupyter_password"))
	s.jupyterPassword.SetPlaceholderText("Password, if the server uses one instead of a token")
	row, _ = addRow(grid, row, "Password", s.jupyterPassword)
	s.jupyterFolder = newEntry(s.data.Str("jupyter_folder"), config.DefaultJupyterFolder)
	row, _ = addRow(grid, row, "Folder in Jupyter", s.jupyterFolder)
	s.jupyterVerifyTLS = newSwitch(s.data.BoolDefault("jupyter_verify_tls", true))
	row, _ = addRow(grid, row, "Verify TLS certificate", s.jupyterVerifyTLS)
	s.jupyterTestButton = newButton("Test JupyterLab", "", func() { s.testJupyter() })
	s.jupyterTestButton.SetHAlign(gtk.ALIGN_START)
	grid.Attach(s.jupyterTestButton, 1, row, 1, 1)
	row++
	s.jupyterNote = noteLabel(settingsform.JupyterNote)
	grid.Attach(s.jupyterNote, 0, row, 2, 1)
}

func (s *SettingsWindow) testJupyter() {
	if s.testingJupyter {
		return
	}
	v := s.collect()
	if v.JupyterURL == "" || config.JupyterProblem(v.Merged(config.NewMap())) != "" {
		s.jupyterNote.SetText(settingsform.TestJupyter(context.Background(), v))
		return
	}
	s.testingJupyter = true
	s.jupyterTestButton.SetSensitive(false)
	s.jupyterNote.SetText("Connecting...")
	s.goBackground(func() {
		text := settingsform.TestJupyter(context.Background(), v)
		s.onMain(func() {
			s.testingJupyter = false
			s.jupyterTestButton.SetSensitive(true)
			s.jupyterNote.SetText(text)
		})
	})
}

// --- Running code tab -------------------------------------------------------------------------

func newSpin(f settingsform.NumberField, value int) *gtk.SpinButton {
	spin, _ := gtk.SpinButtonNewWithRange(float64(f.Lower), float64(f.Upper), 1)
	spin.SetHAlign(gtk.ALIGN_START)
	spin.SetValue(float64(value))
	return spin
}

func (s *SettingsWindow) buildRunning() {
	grid, row := s.page("Running code", ""), 0
	s.autoRun, _ = gtk.ComboBoxTextNew()
	active := 0
	for i, mode := range config.AutoRunModes {
		s.autoRun.AppendText(config.AutoRunLabels[mode])
		if mode == s.vals.AutoRun {
			active = i
		}
	}
	s.autoRun.SetActive(active)
	row, _ = addRow(grid, row, "Run the assistant's code", s.autoRun)
	grid.Attach(noteLabel(settingsform.AutoRunNote), 0, row, 2, 1)
	row++
	for _, f := range settingsform.NumberFields {
		if f.Key == "prompt_width" {
			continue // the General tab
		}
		spin := newSpin(f, s.vals.Numbers[f.Key])
		s.spins[f.Key] = spin
		row, _ = addRow(grid, row, f.Label, spin)
		if f.Key == "restart_wait" {
			grid.Attach(noteLabel(settingsform.RestartNote), 0, row, 2, 1)
			row++
		}
	}
}
