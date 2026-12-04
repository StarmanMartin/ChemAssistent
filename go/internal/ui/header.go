package ui

import (
	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/resultview"
)

// RunModeIcons is the header icon for each auto-run mode (config.AutoRunModes).
var RunModeIcons = map[string]string{"off": "dialog-question-symbolic", "readonly": "emblem-readonly-symbolic",
	"always": "system-run-symbolic"}

// headerActions are what the header's buttons do (the window supplies them).
type headerActions struct {
	Close, Minimize, Settings, NewConversation func()
	SetAutoRun                                 func(mode string)
	SetModel                                   func(model string)
	ReloadModels                               func()
	CancelJob                                  func(id string)
	models                                     func(conv *app.Conversation) app.ModelsView
	BeginMove                                  func(button uint, rootX, rootY int, ts uint32)
	ToggleMaximize                             func()
	// Active is the conversation the header shows (the selected tab); nil = none.
	Active func() *app.Conversation
}

// header is the main window's header bar, shared by all tabs: icon, title, model button, then (right to
// left) close, minimize, settings, new tab, run mode, [dock zone toggles], links, jobs. Model, run mode,
// links and jobs belong to the selected tab's conversation: bind() shows another one's.
type header struct {
	handle *gtk.EventBox // the window has no title bar: drag it by the header
	box    *gtk.Box
	act    headerActions

	runMode *gtk.MenuButton
	mode    string

	modelButton *gtk.MenuButton
	modelLabel  *gtk.Label
	models      *ModelList
	status      *gtk.Label
	reload      *gtk.Button
	popover     *gtk.Popover

	jobsBtn   *gtk.MenuButton
	jobsLabel *gtk.Label

	linksBtn   *gtk.MenuButton
	linksLabel *gtk.Label
	linksPop   *gtk.Popover
	links      *linksBox // the popover's content now
	// ZoneSlot is where the dock's zone toggle buttons go (left of the run-mode button).
	ZoneSlot *gtk.Box
}

func newHeader(act headerActions) *header {
	h := &header{act: act}
	h.box = newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	addClass(h.box, "assistant-header")
	h.handle, _ = gtk.EventBoxNew()
	h.handle.Add(h.box)
	h.handle.AddEvents(int(gdk.BUTTON_PRESS_MASK))
	h.handle.Connect("button-press-event", func(_ *gtk.EventBox, ev *gdk.Event) bool {
		b := gdk.EventButtonNewFromEvent(ev)
		if b.Button() != 1 {
			return false
		}
		if b.Type() == gdk.EVENT_2BUTTON_PRESS {
			act.ToggleMaximize()
		} else {
			act.BeginMove(uint(b.Button()), int(b.XRoot()), int(b.YRoot()), b.Time())
		}
		return true
	})
	if png, err := PanelIconPNG(22); err == nil {
		if pb := pixbufFromPNG(png); pb != nil {
			if img, err := gtk.ImageNewFromPixbuf(pb); err == nil {
				h.box.PackStart(img, false, false, 0)
			}
		}
	}
	h.box.PackStart(newLabel("ChemAssistent", "assistant-title", false, false), false, false, 0)
	h.box.PackStart(h.buildModelButton(), false, false, 0)
	h.box.PackEnd(iconButton("window-close-symbolic", "Close the window (the conversations are saved)", act.Close), false, false, 0)
	h.box.PackEnd(iconButton("window-minimize-symbolic", "Minimize (the Chemotion icon brings it back)", act.Minimize), false, false, 0)
	h.box.PackEnd(iconButton("emblem-system-symbolic", "Settings", act.Settings), false, false, 0)
	h.box.PackEnd(iconButton("list-add-symbolic", "New conversation (a new tab)", act.NewConversation), false, false, 0)
	h.runMode, _ = gtk.MenuButtonNew()
	h.runMode.SetRelief(gtk.RELIEF_NONE)
	h.box.PackEnd(h.runMode, false, false, 0)
	h.ZoneSlot = newBox(gtk.ORIENTATION_HORIZONTAL, 0)
	h.box.PackEnd(h.ZoneSlot, false, false, 0)
	h.box.PackEnd(h.buildLinksButton(), false, false, 0)
	h.box.PackEnd(h.buildJobsButton(), false, false, 0)
	return h
}

// bind shows conv's model, run mode, jobs and links (the selected tab changed); nil clears them.
func (h *header) bind(conv *app.Conversation, links *linksBox) {
	h.setLinks(links)
	if conv == nil {
		return
	}
	h.modelLabel.SetText(conv.ModelLabel(conv.Model()))
	h.setModels(h.act.models(conv))
	h.setRunMode(conv.AutoRun())
	h.setJobs(conv.JobsMenu())
}

// --- auto-run mode -------------------------------------------------------------------------------

// setRunMode sets the button's icon, tooltip and menu for mode (the conversation's current one).
func (h *header) setRunMode(mode string) {
	if _, ok := RunModeIcons[mode]; !ok {
		mode = "off"
	}
	h.mode = mode
	rows := make([]MenuRow, 0, len(config.AutoRunModes))
	for _, item := range config.AutoRunModes {
		item := item
		active := item == mode
		rows = append(rows, MenuRow{Label: config.AutoRunLabels[item], Active: &active, Callback: func() { h.act.SetAutoRun(item) }})
	}
	MenuPopover(h.runMode, rows)
	h.runMode.SetImage(icon(RunModeIcons[mode]))
	h.runMode.SetTooltipText("Code execution: " + config.AutoRunLabels[mode])
	h.runMode.ShowAll()
}

// --- model ---------------------------------------------------------------------------------------

func (h *header) buildModelButton() *gtk.MenuButton {
	btn, _ := gtk.MenuButtonNew()
	btn.SetRelief(gtk.RELIEF_NONE)
	btn.SetTooltipText("Model for this conversation")
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	h.modelLabel = newLabel("", "dim", false, false)
	box.PackStart(h.modelLabel, false, false, 0)
	box.PackStart(icon("pan-down-symbolic"), false, false, 0)
	btn.Add(box)
	// Not MenuPopover: the Gemini API lists hundreds of models, so a search field over a scrolled list.
	h.popover, _ = gtk.PopoverNew(btn)
	h.models = NewModelList(func(model string) {
		h.popover.Popdown()
		glib.IdleAdd(func() bool { h.act.SetModel(model); return false })
	}, config.ModelName, "")
	h.models.Popover = h.popover
	h.status = newLabel("", "dim", true, false)
	h.status.SetMaxWidthChars(40)
	h.reload, _ = gtk.ButtonNewWithLabel("Load again")
	h.reload.SetHAlign(gtk.ALIGN_START)
	h.reload.Connect("clicked", func() { h.act.ReloadModels() })
	content := newBox(gtk.ORIENTATION_VERTICAL, 6)
	content.SetBorderWidth(6)
	content.PackStart(h.models, true, true, 0)
	content.PackStart(h.status, false, false, 0)
	content.PackStart(h.reload, false, false, 0)
	content.ShowAll()
	h.status.Hide()
	h.reload.Hide()
	h.popover.Add(content)
	h.popover.Connect("show", func() { h.models.Prepare(btn) })
	btn.SetPopover(h.popover)
	h.modelButton = btn
	h.models.SetModels(nil, "")
	return btn
}

func (h *header) setModelLabel(label string) { h.modelLabel.SetText(label) }

// setModels fills the list with the app's models, or says why they are missing.
func (h *header) setModels(v app.ModelsView) {
	h.models.SetModels(v.Models, v.Current)
	h.status.SetText(v.Status)
	h.status.SetVisible(v.Status != "")
	h.reload.SetVisible(v.Reload)
}

// --- background jobs -----------------------------------------------------------------------------

func (h *header) buildJobsButton() *gtk.MenuButton {
	btn, _ := gtk.MenuButtonNew()
	btn.SetRelief(gtk.RELIEF_NONE)
	btn.SetTooltipText("Background jobs in JupyterLab")
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	box.PackStart(icon("preferences-system-time-symbolic"), false, false, 0)
	h.jobsLabel = newLabel("", "dim", false, false)
	box.PackStart(h.jobsLabel, false, false, 0)
	btn.Add(box)
	box.ShowAll()
	btn.SetNoShowAll(true) // shown with the first job
	h.jobsBtn = btn
	glib.TimeoutAdd(uint(app.JobMenuRefresh.Milliseconds()), func() bool {
		if p, err := h.jobsBtn.GetParent(); err != nil || p == nil {
			return false // the header is gone
		}
		if conv := h.act.Active(); conv != nil && !h.jobsBtn.GetActive() { // not while the menu is open
			h.setJobs(conv.JobsMenu())
		}
		return true
	})
	return btn
}

// setJobs shows the jobs menu (hidden without jobs).
func (h *header) setJobs(m app.JobsMenu) {
	h.jobsBtn.SetVisible(m.Visible)
	h.jobsLabel.SetText(m.Label)
	var rows []MenuRow
	for i, job := range m.Items {
		job := job
		if i > 0 {
			rows = append(rows, MenuRow{Separator: true})
		}
		rows = append(rows, MenuRow{Label: job.Label})
		if job.Problem != "" {
			rows = append(rows, MenuRow{Label: job.Problem})
		}
		rows = append(rows, MenuRow{Label: "Open its notebook in JupyterLab", Callback: func() { OpenURL(job.NotebookURL) }})
		if job.CanCancel {
			rows = append(rows, MenuRow{Label: "Cancel the job", Callback: func() { h.act.CancelJob(job.ID) }})
		}
	}
	if len(rows) > 0 {
		MenuPopover(h.jobsBtn, rows)
	}
}

// --- links ---------------------------------------------------------------------------------------

func (h *header) buildLinksButton() *gtk.MenuButton {
	btn, _ := gtk.MenuButtonNew()
	btn.SetRelief(gtk.RELIEF_NONE)
	btn.SetTooltipText(resultview.LinksTooltip)
	box := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
	box.PackStart(icon("web-browser-symbolic"), false, false, 0)
	h.linksLabel = newLabel(resultview.LinksLabel(0), "dim", false, false)
	box.PackStart(h.linksLabel, false, false, 0)
	btn.Add(box)
	box.ShowAll()
	btn.SetNoShowAll(true) // shown with the first link
	h.linksPop, _ = gtk.PopoverNew(btn)
	addClass(h.linksPop, "links-popover")
	btn.SetPopover(h.linksPop)
	h.linksBtn = btn
	return btn
}

// setLinks shows links (the selected tab's collection) in the popover; nil or empty hides the button.
func (h *header) setLinks(l *linksBox) {
	if h.links != l {
		if h.links != nil {
			h.linksPop.Remove(h.links.Widget())
		}
		h.links = l
		if l != nil {
			h.linksPop.Add(l.Widget())
		}
	}
	n := 0
	if l != nil {
		n = l.Count()
	}
	h.linksLabel.SetText(resultview.LinksLabel(n))
	h.linksBtn.SetVisible(n > 0)
}
