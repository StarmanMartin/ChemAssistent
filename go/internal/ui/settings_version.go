package ui

import (
	"context"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

// versionRow is the Chemotion tab's "Chemotion version" row: the ELN versions with a chemotionapi
// release (the server's one preselected), an Install button and a note. The Go app installs a release
// on the Jupyter server (kernel provisioning) and its skills and reference into the workspace.
type versionRow struct {
	s      *SettingsWindow
	state  settingsform.VersionState
	label  *gtk.Label
	combo  *gtk.ComboBoxText
	button *gtk.Button
	note   *gtk.Label

	filling       bool
	detectRequest int
	detectTimer   glib.SourceHandle
	listed        bool
}

func newVersionRow(s *SettingsWindow, grid *gtk.Grid, row int) *versionRow {
	r := &versionRow{s: s}
	r.state.Busy = true // listing
	r.readInstalled()
	r.combo, _ = gtk.ComboBoxTextNew()
	r.combo.SetHExpand(true)
	r.combo.Connect("changed", func() { r.onChoice() })
	r.button = newButton("Install", settingsform.InstallTip, func() { r.install() })
	r.button.SetSensitive(false)
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	box.PackStart(r.combo, true, true, 0)
	box.PackStart(r.button, false, false, 0)
	row, r.label = addRow(grid, row, r.state.RowLabel(), box)
	r.note = newLabel("", "dim-label", true, true)
	r.note.SetMaxWidthChars(60)
	grid.Attach(r.note, 1, row, 1, 1)
	r.updateNote()
	return r
}

func (r *versionRow) readInstalled() {
	ws := paths.WorkspaceDir()
	r.state.InstalledTag, r.state.InstalledBranch = apiversions.InstalledTag(ws), apiversions.InstalledBranch(ws)
}

// start lists the releases and reads the server's version (the window opened).
func (r *versionRow) start() {
	s := r.s
	token := s.vals.GithubToken
	s.goBackground(func() {
		list := s.opts.ListTags
		if list == nil {
			list = func(ctx context.Context, token string) ([]string, error) {
				return (&apiversions.Client{Token: token}).ListTags(ctx)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		tags, err := list(ctx, token)
		s.onMain(func() {
			r.state.Busy, r.listed = false, true
			r.state.Tags = tags
			r.state.ListError = ""
			if err != nil {
				r.state.ListError = err.Error()
			}
			r.refresh()
		})
	})
	r.detect()
}

// refresh refills the combo, the button and the note from the state.
func (r *versionRow) refresh() {
	r.state.Developer = r.s.developer != nil && r.s.developer.GetActive()
	r.filling = true
	r.combo.RemoveAll()
	items, active := r.state.Items()
	for _, it := range items {
		r.combo.Append(it.ID, it.Label)
	}
	if active != "" {
		r.combo.SetActiveID(active)
	}
	r.label.SetText(r.state.RowLabel())
	r.filling = false
	r.updateButton()
	r.updateNote()
}

func (r *versionRow) chosen() string { return r.combo.GetActiveID() }

func (r *versionRow) onChoice() {
	if !r.filling {
		r.state.Choice = r.chosen()
		r.state.InstallText = "" // the last install's message belongs to the old choice
	}
	r.updateButton()
	r.updateNote()
}

func (r *versionRow) updateButton() {
	label, ok := r.state.Button(r.chosen())
	r.button.SetLabel(label)
	r.button.SetSensitive(ok)
}

func (r *versionRow) updateNote() { r.note.SetText(r.state.Note()) }

func (r *versionRow) scheduleDetect() {
	if r.detectTimer != 0 {
		glib.SourceRemove(r.detectTimer)
	}
	r.detectTimer = glib.TimeoutAdd(settingsform.DetectDelayMS, func() bool {
		r.detectTimer = 0
		r.detect()
		return false
	})
}

// detect reads the server's ELN version in a goroutine (a stale answer is dropped).
func (r *versionRow) detect() {
	s := r.s
	url := trimRightSlash(trimSpace(entryText(s.url)))
	r.detectRequest++
	request, verify := r.detectRequest, s.verifyTLS.GetActive()
	if !settingsform.URLUsable(url) {
		r.state.Detected, r.state.ELNError, r.state.ELNURL = "", "", ""
		r.afterDetect()
		return
	}
	serverVersion := s.opts.ServerVersion
	if serverVersion == nil {
		serverVersion = settingsform.ServerVersion
	}
	s.goBackground(func() {
		version, errText := serverVersion(context.Background(), url, verify)
		s.onMain(func() {
			if request != r.detectRequest { // not the answer to an earlier URL
				return
			}
			r.state.Detected, r.state.ELNError, r.state.ELNURL = version, errText, url
			if version != "" {
				r.state.Choice = "" // the detected version is preselected again
			}
			r.afterDetect()
		})
	})
}

func (r *versionRow) afterDetect() {
	if r.listed {
		r.refresh()
	} else {
		r.updateNote() // the list is not there yet; it applies the detection
	}
}

// install installs the chosen release on the Jupyter server (and its reference into the workspace).
func (r *versionRow) install() {
	s := r.s
	ref := r.state.SelectedRef(r.chosen())
	if r.state.Busy || ref == "" {
		return
	}
	v := s.collect()
	cfg := config.Config{
		JupyterURL: v.JupyterURL, JupyterToken: v.JupyterToken, JupyterPassword: v.JupyterPassword,
		JupyterFolder: v.JupyterFolder, JupyterVerifyTLS: v.JupyterVerifyTLS, RestartWait: v.Numbers["restart_wait"],
	}
	if problem := config.JupyterProblem(v.Merged(config.NewMap())); problem != "" {
		r.state.InstallText = problem
		r.updateNote()
		return
	}
	r.state.Busy = true
	r.updateButton()
	r.combo.SetSensitive(false)
	s.developer.SetSensitive(false) // it refills the list
	r.state.InstallText = "Installing chemotion_api " + ref + ", this takes a minute..."
	r.updateNote()
	install := s.opts.Install
	if install == nil {
		install = settingsform.Install
	}
	s.goBackground(func() {
		_, text := install(context.Background(), settingsform.InstallOptions{
			Config: cfg, Tag: ref,
			Progress: func(t string) { s.onMain(func() { r.state.InstallText = t; r.updateNote() }) },
		})
		s.onMain(func() {
			r.state.Busy = false
			r.combo.SetSensitive(true)
			s.developer.SetSensitive(true)
			r.readInstalled()
			r.state.InstallText = text
			r.refresh() // moves "(installed)"
		})
	})
}

func trimRightSlash(s string) string {
	for len(s) > 0 && s[len(s)-1] == '/' {
		s = s[:len(s)-1]
	}
	return s
}
