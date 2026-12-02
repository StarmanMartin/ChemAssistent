package settingsform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/lessons"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/training"
)

// Plural is "1 saved conversation" / "3 saved conversations".
func Plural(n int, what string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// HistoryNote is the line next to "Clear history".
func HistoryNote(count int) string { return Plural(count, "saved conversation") }

// TrainingNoteText is the line next to the teaching data buttons ("" = the count).
func TrainingNoteText(text string, count int) string {
	if text != "" {
		return text
	}
	return Plural(count, "conversation") + " recorded"
}

// StorageNote is the line under the keyring switch (StorageLocationFor may probe the keyring: call it in
// a goroutine).
func StorageNote(useKeyring bool) string {
	return "Passwords and tokens are saved in: " + config.StorageLocationFor(useKeyring)
}

// SaveProblem is what "Saved." adds: the first thing missing for the Chemotion, AI or JupyterLab settings
// (Python: config_problem(values) or ai_problem(values) or jupyter_problem(values)).
func SaveProblem(data *config.Map) string {
	if p := config.ConfigProblem(data); p != "" {
		return p
	}
	if p := config.AIProblem(data); p != "" {
		return p
	}
	return config.JupyterProblem(data)
}

// SavedText is the status line after a successful save.
func SavedText(problem string) string {
	if problem == "" {
		problem = "Applies to the next conversation."
	}
	return "Saved. " + problem
}

// SaveLessons writes the edited lessons text when it changed: the lessons shown now (shown), the text in
// the file the form started from (original). A problem, or "" with the text now in the file.
func SaveLessons(edited, original string) (current string, problem string) {
	if edited == original {
		return original, ""
	}
	if lessons.ReadText() != original {
		return original, "The lessons were not saved: the assistant changed them meanwhile. " +
			"Close and open the settings again to edit them."
	}
	if err := lessons.WriteText(edited); err != nil {
		return original, fmt.Sprintf("Could not save the lessons: %v", err)
	}
	return lessons.ReadText(), ""
}

// ClearLessons empties the lessons file.
func ClearLessons() error { return lessons.WriteText("") }

// ExportTraining exports the recorded teaching data into folder with the form's URL, user and secrets
// scrubbed; the text is the summary or the failure. The code of the tool calls is checked in the
// JupyterLab kernel when there is one (the format check of the export), else not at all. Call it in a
// goroutine.
func ExportTraining(ctx context.Context, v *Values, folder string, cfg config.Config) string {
	opts := training.Options{
		Private: map[string]string{"url": v.URL, "user": v.User},
		Redact:  v.RedactValues(),
		Dirs: training.Dirs{
			State: paths.StateDir(), Workspace: paths.WorkspaceDir(), Skills: SkillsDir(),
		},
	}
	var checker *kernel.Checker
	if cfg.Jupyter() {
		if k, closeKernel, err := openJupyterKernel(ctx, cfg, CheckNotebook); err == nil {
			defer closeKernel()
			checker = &kernel.Checker{Runtime: kernel.New(k, kernel.Options{Tag: "v000.0.0"})}
			opts.Checker = checker
		}
	}
	summary, err := training.Export(folder, opts)
	if err != nil {
		return fmt.Sprintf("Export failed: %v", err)
	}
	text := summary.Text()
	if checker != nil && checker.Err() != nil {
		text += fmt.Sprintf(" (The code check in JupyterLab failed: %v)", checker.Err())
	}
	return text
}

// SkillsDir is the app's own skills folder (next to the program, like config.SKILLS_DIR); "" when absent.
func SkillsDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := filepath.Join(filepath.Dir(exe), "skills")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		return dir
	}
	return ""
}
