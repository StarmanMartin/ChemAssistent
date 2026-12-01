package ui

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/docklayout"
	"github.com/StarmanMartin/ChemAssistent/go/internal/eln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/uilogic"
	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// The docking layout (app.py PANELS / PANEL_INFO): each panel's default zone, title, icon and tooltip.
const (
	PanelConversation = "conversation"
	PanelResults      = "results"
	PanelExplorer     = "explorer"
	PanelDetails      = "details"
)

// Panels are the panels' default zones.
var Panels = []docklayout.Panel{
	{ID: PanelConversation, Zone: "bottom"},
	{ID: PanelResults, Zone: "right"},
	{ID: PanelExplorer, Zone: "left"},
	{ID: PanelDetails, Zone: "center"},
}

var panelInfo = map[string][3]string{
	PanelConversation: {"Conversation", "user-available-symbolic", "The chat with the assistant"},
	PanelResults:      {"Results", "view-list-symbolic", "Code to confirm, its output and the links"},
	PanelExplorer:     {"Explorer", "folder-symbolic", "The Chemotion collections and their elements"},
	PanelDetails:      {"Details", "dialog-information-symbolic", "The selected elements and collections"},
}

// SaveDelayMS: a changed layout is saved this long after the last change (in a goroutine).
const SaveDelayMS = 800

// SaveFlushSeconds: quit waits at most this long for the last layout save.
const SaveFlushSeconds = 3 * time.Second

// LayoutSaver saves the dock layout in the config (config.SaveSetting under the config lock, off the main
// thread, one write at a time, the newest value last); one for the program. The binary flushes it at quit.
var LayoutSaver = uilogic.NewSettingSaver("dock_layout", config.SaveSetting)

// loadSavedLayout is the layout a new window starts from: the last window's (even if not written yet),
// else the config's, read without the keyring.
func loadSavedLayout(saver *uilogic.SettingSaver) any {
	if v, ok := saver.Latest(); ok {
		return plainJSON(v)
	}
	raw := config.ReadRawConfig(config.Options{NoSecrets: true})
	return raw.Value("dock_layout")
}

// plainJSON turns the saver's value (a *config.Map with []string lists) into what encoding/json would
// read back from the file ([]any lists), which docklayout.Normalize takes.
func plainJSON(v any) any {
	raw, err := json.Marshal(config.Plain(v))
	if err != nil {
		return nil
	}
	var out any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// notConfigured is the Source of a window without one: every request says Chemotion is not set up.
type notConfigured struct{}

func (notConfigured) err() error                                         { return &eln.Error{Msg: eln.NotConfigured} }
func (n notConfigured) Collections(context.Context) ([]*eln.Node, error) { return nil, n.err() }
func (n notConfigured) Types(context.Context) ([]eln.TypeInfo, error)    { return nil, n.err() }
func (n notConfigured) SaveTypes(_, _ []string) error                    { return n.err() }
func (n notConfigured) Page(context.Context, eln.Collection, string, int, int) (*eln.PageResult, error) {
	return nil, n.err()
}
func (n notConfigured) Details(context.Context, string, int64, string) (views.Model, error) {
	return nil, n.err()
}
func (n notConfigured) Preview(context.Context, string, int64) (*eln.Image, error) {
	return nil, n.err()
}
func (n notConfigured) Download(context.Context, int64, string, int64) (*eln.DownloadResult, error) {
	return nil, n.err()
}

// buildPanels makes the Explorer, the Details panel and the dock with the four panels, and puts the zone
// toggle buttons into the header.
func (w *Window) buildPanels() {
	var src uilogic.Source = notConfigured{}
	if w.opts.Source != nil {
		src = w.opts.Source
	}
	saver := w.opts.LayoutSaver
	if saver == nil {
		saver = LayoutSaver
	}
	w.saver = saver
	var err error
	w.explorer, err = NewExplorerPanel(ExplorerOptions{OpenURL: OpenURL, OpenSettings: w.openSettings,
		Mention: w.chat.InsertMention, OnSelect: w.explorerSelected, Source: src, Install: w.opts.Install})
	if err != nil {
		panic(err)
	}
	w.details, err = NewDetailsPanel(DetailsOptions{OpenURL: OpenURL, Mention: w.chat.InsertMention,
		Request: w.explorer.Request, Source: src, Targets: w.downloadTargets})
	if err != nil {
		panic(err)
	}
	load := w.opts.LoadLayout
	var saved any
	if load != nil {
		saved = load()
	} else {
		saved = loadSavedLayout(saver)
	}
	w.dock, err = NewDock(docklayout.Normalize(saved, Panels), w.layoutChanged)
	if err != nil {
		panic(err)
	}
	widgets := map[string]gtk.IWidget{PanelConversation: w.chat, PanelResults: w.results.Widget(),
		PanelExplorer: w.explorer, PanelDetails: w.details}
	for _, p := range Panels {
		info := panelInfo[p.ID]
		w.dock.AddPanel(p.ID, info[0], info[1], info[2], widgets[p.ID])
	}
	// The zone buttons sit left of the run-mode button.
	for _, b := range w.dock.ToggleButtons() {
		w.hdr.ZoneSlot.PackStart(b, false, false, 0)
	}
	w.dock.Connect("size-allocate", func() { w.dockAllocated() })
	if rv, ok := w.results.(*ResultsView); ok {
		rv.OnClosed = w.conv.ForgetCard
	}
}

// Dock is the window's dock (nil on the prompt), Explorer and Details its panels.
func (w *Window) Dock() *Dock { return w.dock }

// Explorer is the window's Explorer panel.
func (w *Window) Explorer() *ExplorerPanel { return w.explorer }

// Details is the window's Details panel.
func (w *Window) Details() *DetailsPanel { return w.details }

// explorerSelected: the Explorer's selection goes to the chat's chip and the Details panel.
func (w *Window) explorerSelected(items []uilogic.Item) {
	if w.chat != nil {
		chips := make([]SelectionItem, len(items))
		for i, it := range items {
			chips[i] = SelectionItem{Text: it.Text, Label: it.Label, Icon: it.Icon}
		}
		w.chat.SetSelection(chips)
	}
	if w.details != nil {
		w.details.ShowItems(items)
	}
}

// downloadTargets is app.py's download_targets(): where the Details panel puts downloaded files.
func (w *Window) downloadTargets() DownloadTargets {
	id := "explorer"
	if w.conv != nil && w.conv.ID() != "" {
		id = w.conv.ID()
	}
	t := DownloadTargets{Downloads: history.DownloadsDir(id)}
	if w.conv == nil {
		return t
	}
	if bridge := w.conv.Bridge(); bridge != nil && w.conv.ExchangeDir() != "" {
		t.Jupyter = &JupyterTarget{Exchange: w.conv.ExchangeDir(), Sync: func() ([]string, error) {
			bridge.Lock.Lock()
			defer bridge.Lock.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			res, err := bridge.SyncUp(ctx)
			return res.Notes, err
		}}
	}
	return t
}

// dockAllocated: the dock got a new size (the window grew or was resized): set the panes to the saved
// fractions of it. Done on idle (set_position inside a size-allocate re-runs the layout), once per size.
func (w *Window) dockAllocated() {
	size := [2]int{w.dock.GetAllocatedWidth(), w.dock.GetAllocatedHeight()}
	if size == w.dockSize || size[0] <= 1 {
		return
	}
	w.dockSize = size
	glib.IdleAdd(func() bool {
		if !w.closed && w.dock != nil && size == w.dockSize && w.expanded {
			w.dock.ApplySizes(size[0], size[1])
		}
		return false
	})
}

// layoutChanged: the dock reports a change: save it SaveDelayMS after the last one.
func (w *Window) layoutChanged(docklayout.Layout) {
	if w.closed {
		return
	}
	if w.layoutTimer != 0 {
		glib.SourceRemove(w.layoutTimer)
	}
	w.layoutTimer = glib.TimeoutAdd(SaveDelayMS, func() bool {
		w.layoutTimer = 0
		w.saveLayout()
		return false
	})
}

func (w *Window) saveLayout() {
	if w.dock == nil || w.saver == nil {
		return
	}
	w.saver.Save(w.dock.Layout().ConfigValue())
}

// closePanels saves the final layout (also what on_change missed) and ends the Explorer's worker.
func (w *Window) closePanels() {
	if w.layoutTimer != 0 {
		glib.SourceRemove(w.layoutTimer)
		w.layoutTimer = 0
	}
	if w.dock != nil && w.expanded {
		w.saveLayout()
	}
	if w.explorer != nil {
		w.explorer.Close()
	}
}
