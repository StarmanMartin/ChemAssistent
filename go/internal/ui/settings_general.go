package ui

import (
	"context"

	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/issues"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// --- General tab ------------------------------------------------------------------------------

func (s *SettingsWindow) buildGeneral() {
	grid, row := s.page("General", ""), 0
	s.hotkey = newEntry(s.data.Str("hotkey"), "Off (e.g. <Control>space)")
	row, _ = addRow(grid, row, "Global hotkey", s.hotkey)
	note := settingsform.HotkeyNote
	if paths.Windows {
		note += settingsform.HotkeyWindows
	}
	grid.Attach(noteLabel(note), 1, row, 1, 1)
	row++
	f := settingsform.NumberFields[2] // prompt_width
	spin := newSpin(f, s.vals.Numbers[f.Key])
	s.spins[f.Key] = spin
	row, _ = addRow(grid, row, f.Label, spin)

	s.historyAccess = newSwitch(s.data.BoolDefault("history_access", false))
	s.historyAccess.SetTooltipText(settingsform.HistoryTip)
	row, _ = addRow(grid, row, "Assistant may read earlier conversations", s.historyAccess)
	s.extendedTools = newSwitch(s.data.BoolDefault("chemotion_extended_tools", false))
	s.extendedTools.SetTooltipText(settingsform.ExtendedToolsTip)
	row, _ = addRow(grid, row, "Extended Chemotion tools", s.extendedTools)
	grid.Attach(noteLabel(settingsform.ExtendedToolsTip), 1, row, 1, 1)
	row++
	s.clearHistory = newButton("Clear history", "Delete the saved conversations in "+paths.HistoryDir(), func() { s.onClearHistory() })
	s.historyNote = newLabel("", "dim-label", false, false)
	historyRow := newBox(gtk.ORIENTATION_HORIZONTAL, 10)
	historyRow.PackStart(s.clearHistory, false, false, 0)
	historyRow.PackStart(s.historyNote, false, false, 0)
	row, _ = addRow(grid, row, "Conversation history", historyRow)
	s.updateHistoryNote()

	s.trainingData = newSwitch(s.data.BoolDefault("training_data", false))
	row, _ = addRow(grid, row, "Record teaching data (built-in agent)", s.trainingData)
	info := noteLabel(sprintf(settingsform.TrainingInfo, paths.TrainingDir()))
	grid.Attach(info, 1, row, 1, 1)
	row++
	s.trainingNote = newLabel("", "dim-label", true, true)
	s.trainingNote.SetMaxWidthChars(60)
	s.exportButton = newButton("Export training data…", "", func() { s.onExportTraining() })
	s.deleteTraining = newButton("Delete training data", "", func() { s.onDeleteTraining() })
	trainingRow := newBox(gtk.ORIENTATION_HORIZONTAL, 10)
	trainingRow.PackStart(s.exportButton, false, false, 0)
	trainingRow.PackStart(s.deleteTraining, false, false, 0)
	trainingRow.PackStart(s.trainingNote, false, false, 0)
	row, _ = addRow(grid, row, "Teaching data", trainingRow)
	s.updateTrainingNote("")
}

func (s *SettingsWindow) updateHistoryNote() {
	count := history.Count()
	s.historyNote.SetText(settingsform.HistoryNote(count))
	s.clearHistory.SetSensitive(count > 0)
}

func (s *SettingsWindow) onClearHistory() {
	if !s.confirm("Delete all saved conversations?", "They can no longer be continued from the prompt. "+
		"A conversation that is open right now is saved again when it goes on.") {
		return
	}
	n := history.Clear()
	s.setStatus("Deleted " + settingsform.Plural(n, "conversation") + ".")
	s.updateHistoryNote()
}

func (s *SettingsWindow) updateTrainingNote(text string) {
	count := training.Count()
	s.trainingNote.SetText(settingsform.TrainingNoteText(text, count))
	s.deleteTraining.SetSensitive(count > 0)
}

func (s *SettingsWindow) onExportTraining() {
	folder := s.chooseFolder("Export training data to…", "Export")
	if folder == "" {
		return
	}
	v := s.collect()
	cfg := config.Config{JupyterURL: v.JupyterURL, JupyterToken: v.JupyterToken, JupyterPassword: v.JupyterPassword,
		JupyterFolder: v.JupyterFolder, JupyterVerifyTLS: v.JupyterVerifyTLS, RestartWait: v.Numbers["restart_wait"]}
	if config.JupyterProblem(v.Merged(config.NewMap())) != "" {
		cfg.JupyterURL = "" // incomplete settings switch it off, as in LoadConfig
	}
	snapshot := *v
	snapshot.AgentValues = map[string]string{}
	for k, val := range v.AgentValues {
		snapshot.AgentValues[k] = val
	}
	s.exportButton.SetSensitive(false)
	s.updateTrainingNote("Exporting…")
	s.goBackground(func() {
		text := settingsform.ExportTraining(context.Background(), &snapshot, folder, cfg)
		s.onMain(func() {
			s.exportButton.SetSensitive(true)
			s.updateTrainingNote(text)
		})
	})
}

func (s *SettingsWindow) onDeleteTraining() {
	if !s.confirm("Delete all recorded training data?", "The recorded conversations in the training folder are deleted. "+
		"Exports you made earlier stay where you put them.") {
		return
	}
	n := training.Clear()
	s.setStatus("Deleted " + settingsform.Plural(n, "recorded conversation") + ".")
	s.updateTrainingNote("")
}

// --- Developer tab ----------------------------------------------------------------------------

func (s *SettingsWindow) buildDeveloper() {
	grid, row := s.page("Developer", "For developers of chemotion_api."), 1
	s.developer = newSwitch(s.data.BoolDefault("developer_mode", false))
	s.developer.Connect("notify::active", func() { s.versionRow.refresh() })
	row, _ = addRow(grid, row, "Developer mode", s.developer)
	grid.Attach(noteLabel(settingsform.DeveloperNote(issues.Repo)), 1, row, 1, 1)
	row++
	s.githubToken = secretEntry(s.data.Str("github_token"))
	s.githubToken.SetPlaceholderText("Optional: creates the issues directly")
	row, _ = addRow(grid, row, "GitHub token", s.githubToken)
	token := newButton("Create token on GitHub…", settingsform.GithubTokenTip(issues.Repo), func() { s.opts.OpenURL(issues.TokenURL()) })
	classic := newButton("Classic token…", settingsform.ClassicTokenTip(issues.Repo), func() { s.opts.OpenURL(issues.ClassicTokenURL()) })
	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	buttons.PackStart(token, false, false, 0)
	buttons.PackStart(classic, false, false, 0)
	grid.Attach(buttons, 1, row, 1, 1)
	row++
	grid.Attach(noteLabel(settingsform.GithubTokenNote(issues.Repo, paths.IssuesDir())), 1, row, 1, 1)
}

// --- Lessons tab ------------------------------------------------------------------------------

func (s *SettingsWindow) buildLessons() {
	grid := s.page("Lessons", settingsform.LessonsIntro)
	s.lessonsText = lessons.ReadText()
	s.lessonsView, _ = gtk.TextViewNew()
	s.lessonsView.SetMonospace(true)
	s.lessonsView.SetWrapMode(gtk.WRAP_WORD_CHAR)
	s.lessonsView.SetLeftMargin(6)
	s.lessonsView.SetRightMargin(6)
	s.lessonsView.SetTopMargin(6)
	s.lessonsView.SetBottomMargin(6)
	buf, _ := s.lessonsView.GetBuffer()
	buf.SetText(s.lessonsText)
	grid.Attach(scrolledIn(s.lessonsView, 260), 0, 1, 2, 1)
	clear := newButton("Clear lessons", "Delete all lessons in "+paths.LessonsFile(), func() { s.onClearLessons() })
	clear.SetHAlign(gtk.ALIGN_START)
	grid.Attach(clear, 0, 2, 1, 1)
}

// saveLessons writes the edited lessons (after a successful save); a problem, or "".
func (s *SettingsWindow) saveLessons() string {
	buf, _ := s.lessonsView.GetBuffer()
	edited := bufferText(buf)
	current, problem := settingsform.SaveLessons(edited, s.lessonsText)
	if problem != "" {
		return problem
	}
	if edited != s.lessonsText {
		s.lessonsText = current
		buf.SetText(current)
	}
	return ""
}

func (s *SettingsWindow) onClearLessons() {
	if !s.confirm("Delete all lessons?", "New conversations start without them.") {
		return
	}
	if err := settingsform.ClearLessons(); err != nil {
		s.setStatus("Could not clear the lessons: " + err.Error())
		return
	}
	s.lessonsText = ""
	buf, _ := s.lessonsView.GetBuffer()
	buf.SetText("")
	s.setStatus("Deleted the lessons.")
}
