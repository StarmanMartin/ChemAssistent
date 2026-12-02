package ui

import (
	"context"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/settingsform"
)

// The MCP servers tab: the list in config.json (enable switch, Add…, Edit…, Add from JSON…, remove). The
// dialogs edit the entries; their Test button starts the server once (mcp.TestServer, in a goroutine).

func (s *SettingsWindow) buildMCP() {
	grid := s.page("MCP servers", settingsform.MCPIntro)
	s.mcpBox, _ = gtk.ListBoxNew()
	s.mcpBox.SetSelectionMode(gtk.SELECTION_NONE)
	placeholder := newLabel("No MCP servers yet.", "dim-label", false, false)
	setMargin(placeholder, 12)
	placeholder.Show()
	s.mcpBox.SetPlaceholder(placeholder)
	scroller, _ := gtk.ScrolledWindowNew(nil, nil)
	scroller.SetPolicy(gtk.POLICY_NEVER, gtk.POLICY_AUTOMATIC)
	scroller.SetShadowType(gtk.SHADOW_IN)
	scroller.SetHExpand(true)
	scroller.SetVExpand(true)
	scroller.SetMinContentHeight(180)
	scroller.Add(s.mcpBox)
	grid.Attach(scroller, 0, 1, 2, 1)
	add := newButton("Add…", "Add a server: a program (command) or a URL", func() { s.editMCPServer(nil) })
	fromJSON := newButton("Add from JSON…", "Paste the JSON a server's README gives for Claude Desktop, Cursor or VS Code ({\"mcpServers\": {…}})", func() { s.addMCPJSON() })
	buttons := newBox(gtk.ORIENTATION_HORIZONTAL, 8)
	buttons.PackStart(add, false, false, 0)
	buttons.PackStart(fromJSON, false, false, 0)
	grid.Attach(buttons, 0, 2, 2, 1)
	s.mcpNote = newLabel(sprintf(settingsform.MCPNote, paths.ConfigFile()), "dim-label", true, true)
	s.mcpNote.SetMaxWidthChars(60)
	grid.Attach(s.mcpNote, 0, 3, 2, 1)
	s.fillMCPList()
}

// MCPServers are the servers as the list holds them (tests).
func (s *SettingsWindow) MCPServers() []config.MCPServer { return s.mcp.Servers }

func (s *SettingsWindow) fillMCPList() {
	var old []*gtk.Widget
	s.mcpBox.GetChildren().Foreach(func(item any) { old = append(old, item.(*gtk.Widget)) })
	for _, child := range old {
		s.mcpBox.Remove(child)
	}
	for _, server := range s.mcp.Servers {
		name := server.Name
		row := newBox(gtk.ORIENTATION_HORIZONTAL, 10)
		setMargin(row, 8)
		sw := newSwitch(server.Enabled)
		sw.SetVAlign(gtk.ALIGN_CENTER)
		sw.SetTooltipText("Off: kept in the settings, but not started")
		sw.Connect("notify::active", func() { s.mcp.SetEnabled(name, sw.GetActive()) })
		row.PackStart(sw, false, false, 0)
		texts := newBox(gtk.ORIENTATION_VERTICAL, 2)
		title, _ := gtk.LabelNew("")
		title.SetXAlign(0)
		title.SetMarkup("<b>" + glib.MarkupEscapeText(name) + "</b>")
		texts.PackStart(title, false, false, 0)
		summary := settingsform.MCPSummary(server)
		detail := newLabel(summary, "dim-label", false, false)
		detail.SetEllipsize(pango.ELLIPSIZE_END)
		detail.SetMaxWidthChars(50)
		detail.SetTooltipText(summary)
		texts.PackStart(detail, false, false, 0)
		row.PackStart(texts, true, true, 0)
		edit := newButton("Edit…", "", func() {
			for _, item := range s.mcp.Servers {
				if item.Name == name {
					s.editMCPServer(&item)
					return
				}
			}
		})
		edit.SetVAlign(gtk.ALIGN_CENTER)
		remove := iconButton("user-trash-symbolic", "Remove this server", func() {
			s.mcp.Remove(name)
			Run(func() {
				s.fillMCPList()
				s.mcpNote.SetText("Removed " + name + ". Save to apply.")
			})
		})
		remove.SetVAlign(gtk.ALIGN_CENTER)
		row.PackEnd(remove, false, false, 0)
		row.PackEnd(edit, false, false, 0)
		s.mcpBox.Add(row)
	}
	s.mcpBox.ShowAll()
}

func (s *SettingsWindow) addMCPJSON() {
	dialog, _ := gtk.DialogNew()
	dialog.SetTitle("Add MCP servers from JSON")
	dialog.SetTransientFor(s.win)
	dialog.SetModal(true)
	dialog.AddButton("Cancel", gtk.RESPONSE_CANCEL)
	add, _ := dialog.AddButton("Add", gtk.RESPONSE_OK)
	addClass(add, "suggested-action")
	dialog.SetDefaultSize(520, 360)
	area, _ := dialog.GetContentArea()
	area.SetSpacing(8)
	area.SetBorderWidth(12)
	hint := newLabel("Paste the configuration from the server's documentation, e.g.\n"+
		`{"mcpServers": {"filesystem": {"command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "/home/me/Data"]}}}`,
		"dim-label", true, true)
	hint.SetMaxWidthChars(70)
	area.PackStart(hint, false, false, 0)
	view, _ := gtk.TextViewNew()
	view.SetMonospace(true)
	view.SetWrapMode(gtk.WRAP_WORD_CHAR)
	view.SetLeftMargin(6)
	view.SetTopMargin(6)
	area.PackStart(scrolledIn(view, 0), true, true, 0)
	errLabel := newLabel("", "", true, true)
	errLabel.SetMaxWidthChars(70)
	area.PackStart(errLabel, false, false, 0)
	dialog.ShowAll()
	s.mcpJSON = view
	s.mcpJSONError = errLabel
	for dialog.Run() == gtk.RESPONSE_OK {
		if s.applyMCPJSON(textViewText(view), errLabel) {
			break
		}
	}
	s.mcpJSON, s.mcpJSONError = nil, nil
	dialog.Destroy()
}

// applyMCPJSON adds the servers of text; false (with the reason in errLabel) when it holds none.
func (s *SettingsWindow) applyMCPJSON(text string, errLabel *gtk.Label) bool {
	servers, err := settingsform.ParseMCPServers(text)
	if err != nil {
		errLabel.SetText(err.Error())
		return false
	}
	names := ""
	for i, server := range servers {
		s.mcp.Put(server, "")
		if i > 0 {
			names += ", "
		}
		names += server.Name
	}
	s.fillMCPList()
	s.mcpNote.SetText("Added " + names + ". Save to apply; Edit… → Test starts a server once.")
	return true
}

// editMCPServer is the add/edit dialog of one server (nil: a new one).
func (s *SettingsWindow) editMCPServer(server *config.MCPServer) {
	isNew := server == nil
	var current config.MCPServer
	if !isNew {
		current = *server
	}
	edit := settingsform.MCPEditOf(current, isNew)
	dialog, _ := gtk.DialogNew()
	dialog.SetTitle("MCP server")
	dialog.SetTransientFor(s.win)
	dialog.SetModal(true)
	dialog.AddButton("Cancel", gtk.RESPONSE_CANCEL)
	ok, _ := dialog.AddButton("OK", gtk.RESPONSE_OK)
	addClass(ok, "suggested-action")
	dialog.SetDefaultSize(540, -1)
	grid, _ := gtk.GridNew()
	grid.SetColumnSpacing(12)
	grid.SetRowSpacing(8)
	grid.SetBorderWidth(12)
	area, _ := dialog.GetContentArea()
	area.Add(grid)

	textArea := func(text, tip string) (*gtk.ScrolledWindow, *gtk.TextView) {
		view, _ := gtk.TextViewNew()
		view.SetMonospace(true)
		view.SetLeftMargin(6)
		view.SetTopMargin(4)
		view.SetBottomMargin(4)
		buf, _ := view.GetBuffer()
		buf.SetText(text)
		view.SetTooltipText(tip)
		sc := scrolledIn(view, 70)
		sc.SetVExpand(false)
		return sc, view
	}
	name := newEntry(edit.Name, "e.g. filesystem")
	row, _ := addRow(grid, 0, "Name", name)
	kind, _ := gtk.ComboBoxTextNew()
	kind.Append("stdio", "Program (command, stdio)")
	kind.Append("http", "Remote server (URL, Streamable HTTP)")
	if edit.HTTP {
		kind.SetActiveID("http")
	} else {
		kind.SetActiveID("stdio")
	}
	row, _ = addRow(grid, row, "Type", kind)
	command := newEntry(edit.Command, "e.g. npx, uvx, docker")
	argsBox, args := textArea(edit.Args, "One argument per line, e.g.\n-y\n@modelcontextprotocol/server-filesystem\n/home/me/Data")
	envBox, env := textArea(edit.Env, "NAME=value, one per line")
	url := newEntry(edit.URL, "https://example.com/mcp")
	headersBox, headers := textArea(edit.Headers, "Name: value, one per line, e.g. Authorization: Bearer …")
	rows := map[string][]gtk.IWidget{}
	for _, r := range []struct {
		kind, text string
		w          gtk.IWidget
	}{{"stdio", "Command", command}, {"stdio", "Arguments\n(one per line)", argsBox},
		{"stdio", "Environment\n(NAME=value)", envBox}, {"http", "URL", url}, {"http", "Headers\n(Name: value)", headersBox}} {
		var label *gtk.Label
		row, label = addRow(grid, row, r.text, r.w)
		rows[r.kind] = append(rows[r.kind], label, r.w)
	}
	test := newButton("Test", "", nil)
	test.SetHAlign(gtk.ALIGN_START)
	grid.Attach(test, 1, row, 1, 1)
	note := newLabel("", "", true, true)
	note.SetMaxWidthChars(60)
	grid.Attach(note, 0, row+1, 2, 1)

	showKind := func() {
		for k, widgets := range rows {
			for _, w := range widgets {
				w.ToWidget().SetVisible(k == kind.GetActiveID())
			}
		}
		w, _ := dialog.GetSize()
		dialog.Resize(w, 1)
	}
	kind.Connect("changed", showKind)
	grid.ShowAll()
	showKind()
	if s.dialogHook != nil {
		s.dialogHook(dialog, kind)
	}
	collect := func() (config.MCPServer, string) {
		e := settingsform.MCPEdit{Name: entryText(name), HTTP: kind.GetActiveID() == "http", Enabled: edit.Enabled,
			Command: entryText(command), Args: textViewText(args), Env: textViewText(env),
			URL: entryText(url), Headers: textViewText(headers)}
		var others []string
		for _, item := range s.mcp.Servers {
			if item.Name != current.Name || isNew {
				others = append(others, item.Name)
			}
		}
		return e.Collect(others)
	}
	dialogClosed := false
	test.Connect("clicked", func() {
		server, problem := collect()
		if problem != "" {
			note.SetText(problem)
			return
		}
		test.SetSensitive(false)
		note.SetText(settingsform.MCPTestStarting(server.Name))
		s.goBackground(func() {
			text := settingsform.TestMCPServer(context.Background(), server)
			Run(func() {
				if !dialogClosed {
					test.SetSensitive(true)
					note.SetText(text)
				}
			})
		})
	})
	defer func() { dialogClosed = true }()
	for dialog.Run() == gtk.RESPONSE_OK {
		server, problem := collect()
		if problem != "" {
			note.SetText(problem)
			continue
		}
		s.mcp.Put(server, current.Name)
		s.fillMCPList()
		s.mcpNote.SetText(server.Name + ": changed. Save to apply.")
		break
	}
	dialog.Destroy()
}
