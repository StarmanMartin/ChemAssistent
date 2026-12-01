package ui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/gotk3/gotk3/pango"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

// Attachments are files and folders attached to the next message, shown as removable chips;
// filled by the paperclip button (Button) or drag and drop (AcceptDrops).
type Attachments struct {
	*gtk.FlowBox
	Paths    []string
	onChange func() // after the chips changed (e.g. to refocus)
}

// NewAttachments makes an empty, hidden chip box.
func NewAttachments(onChange func()) *Attachments {
	fb, _ := gtk.FlowBoxNew()
	a := &Attachments{FlowBox: fb, onChange: onChange}
	fb.SetSelectionMode(gtk.SELECTION_NONE)
	fb.SetMaxChildrenPerLine(20)
	fb.SetNoShowAll(true)
	return a
}

// Button is the paperclip button with its File… / Folder… menu.
func (a *Attachments) Button() *gtk.MenuButton {
	b, _ := gtk.MenuButtonNew()
	img, _ := gtk.ImageNewFromIconName("mail-attachment-symbolic", gtk.ICON_SIZE_BUTTON)
	b.SetImage(img)
	b.SetTooltipText("Attach a file or a folder (or drop it here)")
	b.SetVAlign(gtk.ALIGN_END)
	MenuPopover(b, []MenuRow{
		{Label: "File…", Callback: func() { a.choose(false) }},
		{Label: "Folder…", Callback: func() { a.choose(true) }},
	})
	return b
}

// AcceptDrops attaches what is dropped onto w.
func (a *Attachments) AcceptDrops(w gtk.IWidget) {
	gtkx.AcceptFileDrops(w, func(paths []string) {
		a.Attach(paths)
		a.changed()
	})
}

// Take returns the attached paths; the chips are emptied.
func (a *Attachments) Take() []string {
	paths := a.Paths
	a.Paths = nil
	a.update()
	return paths
}

func (a *Attachments) changed() {
	if a.onChange != nil {
		a.onChange()
	}
}

func (a *Attachments) choose(folder bool) {
	title, action := "Attach files", gtk.FILE_CHOOSER_ACTION_OPEN
	if folder {
		title, action = "Attach a folder", gtk.FILE_CHOOSER_ACTION_SELECT_FOLDER
	}
	var parent gtk.IWindow
	if top, err := a.GetToplevel(); err == nil {
		if w, ok := top.(*gtk.Window); ok {
			parent = w
		}
	}
	dialog, err := gtk.FileChooserNativeDialogNew(title, parent, action, "Attach", "Cancel")
	if err != nil {
		return
	}
	dialog.SetSelectMultiple(!folder)
	if gtk.ResponseType(dialog.Run()) == gtk.RESPONSE_ACCEPT {
		if names, err := dialog.GetFilenames(); err == nil {
			a.Attach(names)
		}
	}
	dialog.Destroy()
	a.changed()
}

// Attach adds existing paths not attached yet.
func (a *Attachments) Attach(paths []string) {
	for _, p := range paths {
		if p == "" || slices.Contains(a.Paths, p) {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			a.Paths = append(a.Paths, p)
		}
	}
	a.update()
}

func (a *Attachments) update() {
	a.GetChildren().Foreach(func(item any) {
		if w, ok := item.(*gtk.Widget); ok {
			a.Remove(w)
		}
	})
	for _, path := range a.Paths {
		chip := newBox(gtk.ORIENTATION_HORIZONTAL, 4)
		addClass(chip, "attachment-chip")
		folder := isDir(path)
		iconName := "text-x-generic-symbolic"
		if folder {
			iconName = "folder-symbolic"
		}
		chip.PackStart(icon(iconName), false, false, 0)
		name := newLabel(baseName(path)+slash(folder), "", false, false)
		name.SetEllipsize(pango.ELLIPSIZE_MIDDLE)
		name.SetMaxWidthChars(30)
		chip.PackStart(name, false, false, 0)
		chip.PackStart(iconButton("window-close-symbolic", "Remove", func() { a.detach(path) }), false, false, 0)
		chip.SetTooltipText(path)
		chip.ShowAll()
		a.Add(chip)
	}
	a.SetVisible(len(a.Paths) > 0)
}

func (a *Attachments) detach(path string) {
	// the click handler runs inside the chip that update() destroys
	glib.IdleAdd(func() bool {
		if i := slices.Index(a.Paths, path); i >= 0 {
			a.Paths = slices.Delete(a.Paths, i, i+1)
		}
		a.update()
		a.changed()
		return false
	})
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func slash(folder bool) string {
	if folder {
		return "/"
	}
	return ""
}

// baseName is os.path.basename(path.rstrip("/\\")).
func baseName(p string) string {
	return filepath.Base(strings.TrimRight(p, `/\`))
}
