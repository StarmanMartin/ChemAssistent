package resultview

import (
	"encoding/base64"
	"math"
	"path/filepath"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// File is one exchanged file: a link row (name, tooltip = the path, target = the file URI).
type File struct {
	Name, Path, URI string
}

// Page is the model of app.py's result_page(stdout, error, result, outcome).
type Page struct {
	// JobNote: the first line of a started background job ("" otherwise).
	JobNote string
	// Stdout is the printed output (right-stripped, clipped); "" = none ("Output" is shown only
	// when it is not blank).
	Stdout string
	// Error is the error text (right-stripped, clipped); "" = none.
	Error string
	// Result is the `result`, nil when it is not shown; ResultJSON is "Copy JSON"'s text.
	Result     *View
	ResultJSON string
	// Images are the PNG figures (base64), Files the exchanged files, Notes the sync notes.
	Images      []string
	Files       []File
	Notes       []string
	NotebookURL string
}

// Texts of the page (app.py).
const (
	NothingText    = "Nothing was printed and `result` was not set."
	OutputTitle    = "Output"
	ResultTitle    = "Result"
	FilesTitle     = "Files in the exchange folder"
	NotebookLabel  = "Open the notebook in JupyterLab"
	CopyJSONLabel  = "Copy JSON"
	LinksTooltip   = "Every link of this conversation: Chemotion elements, JupyterLab notebooks, files"
	ResultsTitle   = "Results"
	RowLinkTooltip = "Click a row to open it in Chemotion"
	EmptyHint      = "Code the assistant wants to run against Chemotion appears here.\n" +
		"You can read and edit it, then Run or Reject it. Nothing runs without your confirmation."
)

// JobNoteText says that a background job was started.
func JobNoteText(job string) string {
	return "Background job " + job + " started. It runs on in JupyterLab (the job " +
		"menu in the header shows it); the assistant continues when it ends."
}

// BuildPage makes the page model of a finished card. Chemotion's `result` is JSON; for JupyterLab
// the value of the last expression is shown as text (Python showed str(result)).
func BuildPage(r *app.CardResult) Page {
	if r == nil {
		return Page{}
	}
	p := Page{Images: r.Images, Notes: r.Notes, NotebookURL: r.NotebookURL}
	if r.Job != "" {
		p.JobNote = JobNoteText(r.Job)
	}
	if Strip(r.Stdout) != "" {
		p.Stdout = Clip(RStrip(r.Stdout), MaxTextChars)
	}
	if r.Error != "" {
		p.Error = Clip(RStrip(r.Error), MaxTextChars)
	}
	if r.OK {
		var result *Value
		switch {
		case len(r.Result) > 0:
			if v, err := Parse(r.Result); err == nil && v.Kind != Null {
				result = &v
			}
		case r.HasValue:
			v := Text(r.Value)
			result = &v
		}
		if result != nil {
			view := Build(*result)
			p.Result = &view
			p.ResultJSON = Dumps(*result, 2)
		}
	}
	for _, path := range r.ExchangedFiles {
		p.Files = append(p.Files, File{Name: filepath.Base(path), Path: path, URI: app.FileURI(path)})
	}
	return p
}

// Empty says whether the page shows nothing but the "Nothing was printed" line (figures that cannot
// be decoded still count here; the widget code checks them).
func (p Page) Empty() bool {
	return p.JobNote == "" && p.Stdout == "" && p.Error == "" && p.Result == nil && len(p.Images) == 0 &&
		len(p.Files) == 0 && len(p.Notes) == 0 && p.NotebookURL == ""
}

// DecodeImage is base64.b64decode of a figure (padding optional, line breaks ignored).
func DecodeImage(data string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(data)
	}
	return b, err
}

// ScaledSize is the size of a figure shown at most MaxImageWidth wide (Python's round: half to even).
func ScaledSize(width, height int) (int, int) {
	if width <= MaxImageWidth || width == 0 {
		return width, height
	}
	return MaxImageWidth, int(math.RoundToEven(float64(height) * MaxImageWidth / float64(width)))
}
