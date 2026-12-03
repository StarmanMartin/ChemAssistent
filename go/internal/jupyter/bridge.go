package jupyter

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/pyfmt"
)

const (
	// Notebook is the conversation's notebook (every snippet is appended there as a cell).
	Notebook = "analysis.ipynb"
	// JobsFolder holds notebook, state and log of each job; it is never synced.
	JobsFolder = "jobs"
	// MaxJobOutputChars is how much of a job's printed output its state file keeps.
	MaxJobOutputChars = 20000
	// SyncFile is in the local exchange folder: what was transferred.
	SyncFile = ".sync.json"
)

// MaxTransferBytes is the largest file the sync moves (a variable so tests can lower it).
var MaxTransferBytes int64 = 50 * 1024 * 1024

// ProbeTimeout is how long a job kernel gets to answer the probe; FinishWait how long FinishJob waits
// for a run that holds the exchange folder.
var (
	ProbeTimeout = 5 * time.Second
	FinishWait   = 5 * time.Second
)

// JobProbe is how often JobStatus asks a "busy" job kernel itself whether it still runs.
var JobProbe = 300 * time.Second

// Preamble runs silently before every snippet: `exchange` is the folder the kernel started in (the
// conversation's folder), even if a snippet changed the cwd; _ca_fresh says whether the kernel is
// new (variables of earlier runs are gone).
//
//go:embed py/preamble.py
var Preamble string

// JobRunner runs a background job inside its kernel (cwd = <conversation folder>/jobs): `exchange`
// is the conversation folder, prints go to <job id>.log, figures into `exchange` as
// <job id>_figure_<n>.png, the outcome into <job id>.json (state running, then done or failed;
// written atomically).
//
//go:embed py/job_runner.py
var JobRunner string

func kernelspecMeta() map[string]any {
	return map[string]any{
		"kernelspec":    map[string]any{"name": KernelName, "display_name": "Python 3", "language": "python"},
		"language_info": map[string]any{"name": "python"},
	}
}

// introCells are the first cells of a new notebook: someone running it by hand needs `exchange` too.
func introCells() []map[string]any {
	return []map[string]any{
		{"cell_type": "markdown", "metadata": map[string]any{}, "source": "# ChemAssistent analysis\n\nThe assistant appends every snippet it ran here. Files in this " +
			"folder (`exchange`) are shared with ChemAssistent: what the assistant fetched from " +
			"Chemotion arrives here, and what you save here can go back to Chemotion."},
		{"cell_type": "code", "execution_count": nil, "metadata": map[string]any{}, "outputs": []any{},
			"source": "from pathlib import Path\n\nexchange = Path.cwd()  # files shared with ChemAssistent"},
	}
}

// remote is what the exchange sync needs from the server (the Client; a fake in tests).
type remote interface {
	Files(ctx context.Context, folder string) (map[string]Model, error)
	Download(ctx context.Context, path string) ([]byte, error)
	Upload(ctx context.Context, path string, data []byte) (Model, error)
	EnsureDir(ctx context.Context, path string) error
}

// Bridge is one conversation's notebook, kernel and exchange folder. It implements jobs.Bridge and
// jobs.Starter. Methods are safe for concurrent use; Run, StartJob and the syncs take Lock (one run
// or sync per exchange folder at a time).
type Bridge struct {
	Client *Client
	// Lock is shared by every Bridge of the same local folder (FolderLock).
	Lock *Lock

	contents  remote
	folder    string
	notebook  string
	localDir  string
	ranBefore bool

	mu     sync.Mutex
	probed map[string]time.Time // job id -> when JobStatus last asked its kernel
}

// NewBridge makes the bridge of one conversation: remote folder <jupyter_folder>/<conversation id>,
// local exchange folder localDir (not created yet).
func NewBridge(cfg config.Config, conversationID, localDir string) *Bridge {
	client := NewClient(OptionsFrom(cfg))
	folder := cfg.JupyterFolder + "/" + conversationID
	return &Bridge{Client: client, contents: client, folder: folder, notebook: folder + "/" + Notebook,
		localDir: localDir, Lock: FolderLock(localDir), probed: map[string]time.Time{}}
}

// Folder is the remote folder of the conversation (the job registry's "folder").
func (b *Bridge) Folder() string { return b.folder }

// Notebook is the remote path of the conversation's notebook.
func (b *Bridge) Notebook() string { return b.notebook }

// LocalDir is the local exchange folder.
func (b *Bridge) LocalDir() string { return b.localDir }

// Server is the Jupyter server's base URL.
func (b *Bridge) Server() string { return b.Client.Base() }

// NotebookURL opens the conversation's notebook in JupyterLab.
func (b *Bridge) NotebookURL() string { return b.Client.Base() + "/lab/tree/" + quotePath(b.notebook) }

// RanBefore: the notebook had cells of earlier runs (set by the first Run, also after a resume).
func (b *Bridge) RanBefore() bool { return b.ranBefore }

// --- the exchange folder ---------------------------------------------------------

type manifest struct {
	Local  map[string][]int64
	Remote map[string]string
	extra  map[string]json.RawMessage
}

func (b *Bridge) readManifest() manifest {
	m := manifest{Local: map[string][]int64{}, Remote: map[string]string{}}
	raw, err := os.ReadFile(filepath.Join(b.localDir, SyncFile))
	if err != nil {
		return m
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return m
	}
	for k, v := range fields {
		switch k {
		case "local":
			var l map[string][]int64
			if json.Unmarshal(v, &l) == nil && l != nil {
				m.Local = l
			}
		case "remote":
			var r map[string]string
			if json.Unmarshal(v, &r) == nil && r != nil {
				m.Remote = r
			}
		default:
			if m.extra == nil {
				m.extra = map[string]json.RawMessage{}
			}
			m.extra[k] = v
		}
	}
	return m
}

func (b *Bridge) saveManifest(m manifest) error {
	out := map[string]any{"local": m.Local, "remote": m.Remote}
	for k, v := range m.extra {
		out[k] = v
	}
	return writePrivateJSON(filepath.Join(b.localDir, SyncFile), out)
}

func signature(info fs.FileInfo) []int64 { return []int64{info.Size(), info.ModTime().UnixNano()} }

func sameSignature(a, b []int64) bool {
	return len(a) == 2 && len(b) == 2 && a[0] == b[0] && a[1] == b[1]
}

// localFiles are the real files of the exchange folder (slash path -> OS path): no symlinks, nothing
// below a dotfile.
func (b *Bridge) localFiles() (map[string]string, []string, error) {
	files := map[string]string{}
	var order []string
	err := filepath.WalkDir(b.localDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if path == b.localDir {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(b.localDir, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		files[rel] = path
		order = append(order, rel)
		return nil
	})
	return files, order, err
}

// MarkLocal records files the app wrote itself (figures) as known, so they are not uploaded.
func (b *Bridge) MarkLocal(files []string) error {
	m := b.readManifest()
	for _, path := range files {
		rel, err := filepath.Rel(b.localDir, path)
		if err != nil {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		m.Local[filepath.ToSlash(rel)] = signature(info)
	}
	return b.saveManifest(m)
}

// SyncResult lists the files a sync moved and notes for the agent.
type SyncResult struct {
	Files []string
	Notes []string
}

// SyncUp uploads what is new in the local exchange folder. The caller holds Lock.
func (b *Bridge) SyncUp(ctx context.Context) (SyncResult, error) {
	m := b.readManifest()
	res := SyncResult{Files: []string{}, Notes: []string{}}
	files, order, err := b.localFiles()
	if err != nil {
		return res, err
	}
	for _, rel := range order {
		info, err := os.Stat(files[rel])
		if err != nil {
			continue
		}
		sig := signature(info)
		if sameSignature(m.Local[rel], sig) {
			continue
		}
		if sig[0] > MaxTransferBytes {
			res.Notes = append(res.Notes, fmt.Sprintf("%s was not sent to JupyterLab: larger than %d MB.", rel, MaxTransferBytes>>20))
			m.Local[rel] = sig
			continue
		}
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			if err := b.contents.EnsureDir(ctx, b.folder+"/"+rel[:i]); err != nil {
				_ = b.saveManifest(m)
				return res, err
			}
		}
		data, err := os.ReadFile(files[rel])
		if err != nil {
			continue
		}
		model, err := b.contents.Upload(ctx, b.folder+"/"+rel, data)
		if err != nil {
			_ = b.saveManifest(m)
			return res, err
		}
		m.Local[rel] = sig
		m.Remote[rel] = model.LastModified
		res.Files = append(res.Files, rel)
	}
	return res, b.saveManifest(m)
}

// within resolves target (also through symlinks that exist) and says whether it lies inside root.
func within(root, rel string) (string, bool) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || filepath.IsAbs(filepath.FromSlash(rel)) ||
		filepath.VolumeName(filepath.FromSlash(rel)) != "" {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		realRoot, _ = filepath.Abs(root)
	}
	target := filepath.Join(realRoot, filepath.FromSlash(rel))
	// Follow the symlinks of the part that exists.
	probe, tail := target, ""
	for {
		if real, err := filepath.EvalSymlinks(probe); err == nil {
			target = filepath.Join(real, tail)
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		tail = filepath.Join(filepath.Base(probe), tail)
		probe = parent
	}
	r, err := filepath.Rel(realRoot, target)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", false
	}
	return target, true
}

// SyncDown downloads what is new in the Jupyter folder (the notebook and jobs/ never). The caller
// holds Lock. Nothing is written outside the local folder.
func (b *Bridge) SyncDown(ctx context.Context) (SyncResult, error) {
	m := b.readManifest()
	res := SyncResult{Files: []string{}, Notes: []string{}}
	files, err := b.contents.Files(ctx, b.folder)
	if err != nil {
		return res, err
	}
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sortStrings(names)
	for _, rel := range names {
		model := files[rel]
		if rel == Notebook || rel == ConversationCopy || strings.HasPrefix(rel, JobsFolder+"/") || m.Remote[rel] == model.LastModified {
			continue
		}
		// Skipped files are not recorded: their note comes again with every sync.
		if model.Size > MaxTransferBytes {
			res.Notes = append(res.Notes, fmt.Sprintf("%s was not copied from JupyterLab: larger than %d MB.", rel, MaxTransferBytes>>20))
			continue
		}
		target, ok := within(b.localDir, rel)
		if !ok {
			res.Notes = append(res.Notes, fmt.Sprintf("%s was not copied from JupyterLab: its path leaves the exchange folder.", rel))
			continue
		}
		data, err := b.contents.Download(ctx, b.folder+"/"+rel)
		if err != nil {
			_ = b.saveManifest(m)
			return res, err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			_ = b.saveManifest(m)
			return res, err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			_ = b.saveManifest(m)
			return res, err
		}
		m.Remote[rel] = model.LastModified
		if info, err := os.Stat(target); err == nil {
			m.Local[rel] = signature(info)
		}
		res.Files = append(res.Files, rel)
	}
	return res, b.saveManifest(m)
}

// --- running code -----------------------------------------------------------------

func (b *Bridge) appendCell(ctx context.Context, code, purpose string, outcome *Outcome) error {
	raw, err := b.Client.ReadNotebook(ctx, b.notebook)
	if err != nil {
		return err
	}
	var notebook map[string]json.RawMessage
	if json.Unmarshal(raw, &notebook) != nil || notebook == nil {
		return nil
	}
	var cells []json.RawMessage
	if json.Unmarshal(notebook["cells"], &cells) != nil || notebook["cells"] == nil {
		return nil
	}
	meta := map[string]any{}
	if purpose != "" {
		meta["chemassistent"] = map[string]any{"purpose": purpose}
	}
	outputs := outcome.Outputs
	if outputs == nil {
		outputs = []map[string]any{}
	}
	cell, err := json.Marshal(map[string]any{"cell_type": "code", "execution_count": outcome.ExecutionCount,
		"metadata": meta, "outputs": outputs, "source": code})
	if err != nil {
		return err
	}
	notebook["cells"], _ = json.Marshal(append(cells, cell))
	return b.Client.WriteNotebook(ctx, b.notebook, notebook)
}

func (b *Bridge) ensureNotebook(ctx context.Context) error {
	if err := b.contents.EnsureDir(ctx, b.folder); err != nil {
		return err
	}
	m, err := b.Client.Get(ctx, b.notebook, false, "")
	if err != nil {
		return err
	}
	if m != nil {
		b.ranBefore = true
		return nil
	}
	return b.Client.WriteNotebook(ctx, b.notebook, map[string]any{
		"cells": introCells(), "metadata": kernelspecMeta(), "nbformat": 4, "nbformat_minor": 5})
}

// RunOutcome is the outcome of an Execute plus what the exchange sync moved.
type RunOutcome struct {
	*Outcome
	Uploaded   []string
	Downloaded []string
	Notes      []string
	// NewKernel: the kernel is new, so variables of earlier runs are gone.
	NewKernel   bool
	NotebookURL string
	Kernel      string
}

// Run syncs up, runs code in the notebook's kernel, records the cell and syncs down. Cancelling ctx
// interrupts the code (the rest still runs); timeout 0 = none.
func (b *Bridge) Run(ctx context.Context, code, purpose string, timeout time.Duration) (*RunOutcome, error) {
	b.Lock.Lock()
	defer b.Lock.Unlock()
	if err := os.MkdirAll(b.localDir, 0o755); err != nil {
		return nil, err
	}
	bg := context.WithoutCancel(ctx)
	if err := b.ensureNotebook(bg); err != nil {
		return nil, err
	}
	up, err := b.SyncUp(bg)
	if err != nil {
		return nil, err
	}
	notes := up.Notes
	kernel, err := b.Client.Session(bg, b.notebook)
	if err != nil {
		return nil, err
	}
	pre, err := b.Client.Execute(ctx, kernel, Preamble, ExecuteOptions{Timeout: 30 * time.Second, Silent: true,
		UserExpressions: map[string]string{"fresh": "_ca_fresh"}})
	if err != nil {
		return nil, err
	}
	if !pre.OK {
		return nil, jerr("The kernel did not answer: %s", pre.Error)
	}
	fresh := pre.UserExpressions["fresh"].Text()
	outcome, err := b.Client.Execute(ctx, kernel, code, ExecuteOptions{Timeout: timeout})
	if err != nil {
		return nil, err
	}
	newKernel := fresh == "True" && b.ranBefore
	if outcome.Unresponsive {
		// The kernel ignored the interrupt: it would block every later run of this conversation.
		if err := b.Client.Restart(bg, kernel); err != nil {
			notes = append(notes, fmt.Sprintf("The kernel did not react to the interrupt; restarting it failed: %v", err))
		} else {
			notes = append(notes, "The kernel did not react to the interrupt and was restarted.")
			newKernel = true
		}
	}
	if err := b.appendCell(bg, code, purpose, outcome); err != nil {
		var je *JupyterError
		if !errors.As(err, &je) {
			return nil, err
		}
		notes = append(notes, fmt.Sprintf("The cell was not added to %s: %v", Notebook, err))
	}
	down, err := b.SyncDown(bg)
	if err != nil {
		return nil, err
	}
	notes = append(notes, down.Notes...)
	return &RunOutcome{Outcome: outcome, Uploaded: up.Files, Downloaded: down.Files, Notes: notes,
		NewKernel: newKernel, NotebookURL: b.NotebookURL(), Kernel: kernel}, nil
}

// Close shuts down the notebook's session and kernel (headless conversation end).
func (b *Bridge) Close(ctx context.Context) error { return b.Client.CloseSession(ctx, b.notebook) }

// --- background jobs ----------------------------------------------------------------

func (b *Bridge) jobNotebook(jobID string) string {
	return b.folder + "/" + JobsFolder + "/" + jobID + ".ipynb"
}

// JobURL opens the job's notebook in JupyterLab.
func (b *Bridge) JobURL(jobID string) string {
	return b.Client.Base() + "/lab/tree/" + quotePath(b.jobNotebook(jobID))
}

// StartJob syncs up and starts code in a new kernel of its own (the notebook jobs/<id>.ipynb shows the
// code); it returns at once, the job runs on in Jupyter. Implements jobs.Starter.
func (b *Bridge) StartJob(jobID, code, purpose string) (jobs.Started, error) {
	b.Lock.Lock()
	defer b.Lock.Unlock()
	ctx := context.Background()
	if err := os.MkdirAll(b.localDir, 0o755); err != nil {
		return jobs.Started{}, err
	}
	if err := b.ensureNotebook(ctx); err != nil {
		return jobs.Started{}, err
	}
	up, err := b.SyncUp(ctx)
	if err != nil {
		return jobs.Started{}, err
	}
	if err := b.contents.EnsureDir(ctx, b.folder+"/"+JobsFolder); err != nil {
		return jobs.Started{}, err
	}
	notebook := b.jobNotebook(jobID)
	err = b.Client.WriteNotebook(ctx, notebook, map[string]any{
		"cells": []map[string]any{
			{"cell_type": "markdown", "metadata": map[string]any{}, "source": fmt.Sprintf(
				"# Background job %s\n\n%s\n\nChemAssistent runs the code below in this notebook's kernel. Its state is in `%s.json`, its printed output in "+
					"`%s.log` (both in this folder); files go to the conversation folder "+
					"(`exchange`).", jobID, purpose, jobID, jobID)},
			{"cell_type": "code", "execution_count": nil, "metadata": map[string]any{}, "outputs": []any{}, "source": code},
		},
		"metadata": kernelspecMeta(), "nbformat": 4, "nbformat_minor": 5})
	if err != nil {
		return jobs.Started{}, err
	}
	kernel, err := b.Client.Session(ctx, notebook)
	if err != nil {
		return jobs.Started{}, err
	}
	run := fmt.Sprintf("%s\n_ca_job(%s, %s, %d)\n", JobRunner, pyfmt.Quote(code), pyfmt.Quote(jobID), MaxJobOutputChars)
	if err := b.Client.Start(ctx, kernel, run); err != nil {
		// The job is never recorded, so nobody else would shut its kernel down.
		_ = b.Client.CloseSession(ctx, notebook)
		return jobs.Started{}, err
	}
	return jobs.Started{Kernel: kernel, NotebookURL: b.JobURL(jobID), Uploaded: up.Files, Notes: up.Notes}, nil
}

func (b *Bridge) jobStateFile(ctx context.Context, jobID string) jobs.Status {
	text, ok, err := b.Client.ReadText(ctx, b.folder+"/"+JobsFolder+"/"+jobID+".json")
	status := jobs.Status{State: "running"}
	if err != nil || !ok {
		return status
	}
	var parsed jobs.Status
	if json.Unmarshal([]byte(text), &parsed) == nil {
		return parsed // not valid JSON: being written; next time
	}
	return status
}

// JobStatus reads the job's state file (running, done or failed). A running job keeps its kernel
// busy until it wrote its outcome, so a kernel that is gone or not busy (Jupyter restarts a kernel
// that died, e.g. out of memory, under the same id) means the job is "lost". Implements jobs.Bridge.
func (b *Bridge) JobStatus(jobID, kernelID string) (jobs.Status, error) {
	ctx := context.Background()
	status := b.jobStateFile(ctx, jobID)
	if status.State != "running" {
		return status, nil
	}
	kernel, exists, err := b.Client.KernelState(ctx, kernelID)
	if err != nil {
		return status, err
	}
	if exists && kernel == "busy" {
		// Jupyter may still say "busy" for a kernel it restarted after a crash; now and then ask
		// the kernel itself.
		b.mu.Lock()
		last, seen := b.probed[jobID]
		if seen && time.Since(last) < JobProbe {
			b.mu.Unlock()
			return status, nil
		}
		b.probed[jobID] = time.Now()
		b.mu.Unlock()
		answers, err := b.Client.Answers(ctx, kernelID, ProbeTimeout)
		if err != nil {
			return status, err
		}
		if !answers {
			return status, nil
		}
		kernel = "idle"
	}
	status = b.jobStateFile(ctx, jobID) // it may have just ended
	if status.State != "running" {
		return status, nil
	}
	gone := fmt.Sprintf("was restarted (now %s)", kernel)
	if !exists || kernel == "dead" {
		gone = "is gone"
	}
	status.State = "lost"
	status.Error = fmt.Sprintf("The job's kernel %s: it ran out of memory or crashed, JupyterLab restarted, "+
		"or the kernel was shut down or culled.", gone)
	return status, nil
}

// JobLog is the end (at most chars characters) of the job's printed output so far.
func (b *Bridge) JobLog(jobID string, chars int) (string, error) {
	text, _, err := b.Client.ReadText(context.Background(), b.folder+"/"+JobsFolder+"/"+jobID+".log")
	if err != nil {
		return "", err
	}
	if r := []rune(text); len(r) > chars {
		return string(r[len(r)-chars:]), nil
	}
	return text, nil
}

// FinishJob shuts the job's kernel down and copies new files back; jobs.ErrBusy while a run holds the
// folder. Implements jobs.Bridge.
func (b *Bridge) FinishJob(jobID string) (jobs.Finish, error) {
	ctx := context.Background()
	if err := b.Client.CloseSession(ctx, b.jobNotebook(jobID)); err != nil {
		return jobs.Finish{}, err
	}
	if !b.Lock.TryLock(FinishWait) {
		return jobs.Finish{}, jobs.ErrBusy
	}
	defer b.Lock.Unlock()
	res := SyncResult{Files: []string{}, Notes: []string{}}
	if info, err := os.Stat(b.localDir); err == nil && info.IsDir() {
		var err error
		if res, err = b.SyncDown(ctx); err != nil {
			return jobs.Finish{}, err
		}
	}
	return jobs.Finish{Downloaded: res.Files, Notes: res.Notes}, nil
}

// CancelJob shuts the job's kernel down. Implements jobs.Bridge.
func (b *Bridge) CancelJob(jobID string) error {
	return b.Client.CloseSession(context.Background(), b.jobNotebook(jobID))
}

func sortStrings(s []string) { sort.Strings(s) }

// writePrivateJSON writes JSON (indent 2, like write_private_json) atomically, readable only by the user.
func writePrivateJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := paths.Replace(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
