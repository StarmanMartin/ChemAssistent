// Package jobs is the registry of background jobs in JupyterLab and its
// watcher (port of jobs.py; no GUI).
//
// The agent's start_jupyter_job starts code in a kernel of its own (through
// the Bridge, the Jupyter side) and returns at once; the job is recorded in
// jobs.json. The watcher goroutine polls every running job every Poll (also
// after a restart of the app: everything is in files, the job itself runs on
// the Jupyter server). When a job ends it shuts its kernel down, copies new
// files into the conversation's exchange folder and stores a report for the
// agent. The watcher is the only one that ends a job: Cancel just marks it
// "cancelling" (the watcher then shuts the kernel down, also after a
// restart), so a job ends exactly once. The app delivers the report into its
// conversation as a new turn (when the conversation is open and idle, or as
// soon as it is continued from the history) and notifies the user otherwise.
//
// Everything that talks to JupyterLab goes through the Provider/Bridge
// interfaces below; the real implementation comes with G3.
package jobs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
)

// Poll is how often the watcher checks the running jobs.
var Poll = 30 * time.Second

// KeepS: delivered jobs are forgotten after this many seconds.
var KeepS = float64(30 * 86400)

const (
	// ProgressChars is the printed output of a running job that jupyter_jobs shows the agent.
	ProgressChars = 1500
	// ReportOutputChars is the printed output in a report: its end, so the report fits into one
	// answer (agent MAX_ANSWER_CHARS) without losing its last lines.
	ReportOutputChars = 8000
	// ReportHeader starts the user message that carries job reports to the agent; the chat shows it as notes.
	ReportHeader = "[Background job report]\n"
	// UserText precedes a message the user typed meanwhile.
	UserText = "\n\n[Message from the user]\n"
)

// Finished are the states of a job that ended.
var Finished = []string{"done", "failed", "lost", "cancelled"}

// ActiveStates are the states the watcher still looks after.
var ActiveStates = []string{"running", "cancelling"}

// NewID is a fresh job id ("job-" and six hex digits).
func NewID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "job-" + hex.EncodeToString(b)
}

// JupyterError is a problem with JupyterLab (unreachable, off, another server, ...); the watcher
// records its text as the job's problem and tries again next round.
type JupyterError struct{ Message string }

func (e *JupyterError) Error() string { return e.Message }

// ErrBusy is returned by FinishJob while a run holds the exchange folder (Python's TimeoutError):
// the job is finished in the next round.
var ErrBusy = errors.New("the exchange folder is busy")

// Bridge is the Jupyter side of one job's conversation (jupyter.JupyterBridge in Python).
type Bridge interface {
	// JobStatus reads the job's outcome file; a "running" job whose kernel is gone or not busy is
	// reported as "lost".
	JobStatus(jobID, kernel string) (Status, error)
	// CancelJob shuts the job's kernel down.
	CancelJob(jobID string) error
	// FinishJob closes the job's session and syncs the exchange folder down (ErrBusy: try again).
	FinishJob(jobID string) (Finish, error)
	// JobLog is the end (at most chars) of what the job printed so far.
	JobLog(jobID string, chars int) (string, error)
}

// Provider gives the bridge of a job's conversation for the current settings: it checks that
// JupyterLab is on and that the job's server is the configured one (JupyterError otherwise) and
// sets the bridge's folder and notebook to the job's. The real one caches bridges per
// (conversation, config).
type Provider interface {
	Bridge(job Job, cfg config.Config) (Bridge, error)
}

// Started is what starting a job on the Jupyter side returned.
type Started struct {
	Kernel      string
	NotebookURL string
	// Uploaded are the files sent up before the start; Notes are texts for the agent.
	Uploaded []string
	Notes    []string
}

// Starter is the Jupyter side of starting a job (JupyterBridge.start_job); it runs in the
// agent's worker goroutine.
type Starter interface {
	// Server is the JupyterLab base URL, Folder the conversation's remote folder.
	Server() string
	Folder() string
	StartJob(jobID, code, purpose string) (Started, error)
}

// StartResult is the recorded job plus what the start reported.
type StartResult struct {
	Job      Job
	Uploaded []string
	Notes    []string
}

// Jobs is the registry (jobs.json) and the watcher goroutine.
type Jobs struct {
	// OnChange is called when a job ended, started, its problem changed or reports were delivered
	// (from the watcher or the caller's goroutine); set before Start.
	OnChange func()
	// Provider is the Jupyter side of the watcher and of Info.
	Provider Provider
	// LoadConfig reads the current settings (default: config.LoadConfig).
	LoadConfig func() (config.Config, error)

	mu   sync.Mutex
	jobs []Job

	wmu      sync.Mutex
	watching bool
	stop     chan struct{}
	done     chan struct{}
	wakeup   chan struct{}
}

// New reads the registry; a missing or broken file starts empty.
func New(onChange func(), provider Provider) *Jobs {
	j := &Jobs{OnChange: onChange, Provider: provider, wakeup: make(chan struct{}, 1),
		LoadConfig: func() (config.Config, error) { return config.LoadConfig(config.Options{}) }}
	j.jobs = []Job{}
	if raw, err := os.ReadFile(paths.JobsFile()); err == nil {
		var list []json.RawMessage
		if json.Unmarshal(raw, &list) == nil {
			for _, item := range list {
				var job Job
				if json.Unmarshal(item, &job) == nil && job.ID != "" && len(bytes.TrimSpace(item)) > 0 && item[0] == '{' {
					j.jobs = append(j.jobs, job)
				}
			}
		}
	}
	return j
}

func (j *Jobs) changed() {
	if j.OnChange != nil {
		j.OnChange()
	}
}

// --- the registry -------------------------------------------------------------

// save prunes and writes the registry; the caller holds the lock.
func (j *Jobs) save() {
	now := nowSeconds()
	kept := j.jobs[:0]
	for _, job := range j.jobs {
		finished := now
		if job.Finished != nil && *job.Finished != 0 {
			finished = *job.Finished
		}
		if !(job.Delivered && now-finished > KeepS) {
			kept = append(kept, job)
		}
	}
	j.jobs = kept
	if err := writePrivateJSON(paths.JobsFile(), j.jobs); err != nil {
		slog.Warn("Could not save the job list", "error", err)
	}
}

// writePrivateJSON is config.write_private_json: indent 2, trailing newline, 0600, atomic.
func writePrivateJSON(file string, data any) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(data); err != nil {
		return err
	}
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return paths.Replace(tmp, file)
}

// Add records a job (silent: no OnChange).
func (j *Jobs) Add(job Job) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jobs = append(j.jobs, job)
	j.save()
}

// Update changes a job with change; with onlyState != "" only while it is in that state
// ("running" is Python's only_running). False if nothing changed.
func (j *Jobs) Update(id, onlyState string, change func(*Job)) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := range j.jobs {
		if j.jobs[i].ID == id && (onlyState == "" || j.jobs[i].State == onlyState) {
			change(&j.jobs[i])
			j.save()
			return true
		}
	}
	return false
}

// List is a copy of the jobs, of one conversation when it is not "".
func (j *Jobs) List(conversation string) []Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := []Job{}
	for _, job := range j.jobs {
		if conversation == "" || job.Conversation == conversation {
			out = append(out, job.clone())
		}
	}
	return out
}

// Undelivered are the finished jobs whose report did not reach the agent yet.
func (j *Jobs) Undelivered(conversation string) []Job {
	out := []Job{}
	for _, job := range j.List(conversation) {
		if job.IsFinished() && !job.Delivered {
			out = append(out, job)
		}
	}
	return out
}

// MarkDelivered records that the reports of these jobs reached the agent.
func (j *Jobs) MarkDelivered(list []Job) {
	if len(list) == 0 {
		return
	}
	for _, job := range list {
		j.Update(job.ID, "", func(x *Job) { x.Delivered = true })
	}
	j.changed()
}

// --- JupyterLab ---------------------------------------------------------------------

// StartJob starts code through the bridge and records the job; it runs in a worker goroutine.
func (j *Jobs) StartJob(starter Starter, conversation, code, purpose string) (StartResult, error) {
	id := NewID()
	started, err := starter.StartJob(id, code, purpose)
	if err != nil {
		return StartResult{}, err
	}
	job := Job{ID: id, Conversation: conversation, Purpose: purpose, Server: starter.Server(), Folder: starter.Folder(),
		Kernel: started.Kernel, NotebookURL: started.NotebookURL, Started: nowSeconds(), State: "running", Wake: true}
	j.Add(job)
	j.changed()
	return StartResult{Job: job, Uploaded: started.Uploaded, Notes: started.Notes}, nil
}

// Cancel asks a running job to stop. The watcher shuts its kernel down and reports it (or its real
// outcome, if it ended meanwhile); the report goes to the agent with the next message, without
// starting a turn.
func (j *Jobs) Cancel(id string) bool {
	if !j.Update(id, "running", func(x *Job) { x.State, x.Wake = "cancelling", false }) {
		return false
	}
	j.changed()
	j.Wake()
	return true
}

// Info is the jupyter_jobs tool: this conversation's jobs, with the latest output of running ones
// (runs in the agent's goroutine).
func (j *Jobs) Info(conversation string) string {
	list := j.List(conversation)
	if len(list) == 0 {
		return "This conversation has no background jobs."
	}
	cfg, err := j.LoadConfig()
	haveConfig := err == nil
	var lines []string
	for _, job := range list {
		end := nowSeconds()
		if job.Finished != nil && *job.Finished != 0 {
			end = *job.Finished
		}
		purpose := job.Purpose
		if purpose == "" {
			purpose = "no purpose"
		}
		line := fmt.Sprintf("- %s (%s): %s (%s)", job.ID, purpose, job.State, Duration(end-job.Started))
		if job.Problem != "" {
			line += "; cannot check it: " + job.Problem
		}
		if job.Active() && haveConfig {
			tail, err := j.log(job, cfg)
			switch {
			case err != nil:
				line += "\n  Cannot read its output: " + err.Error()
			case strings.TrimFunc(tail, pyIsSpace) != "":
				line += "\n  Latest printed output:\n" + tail
			default:
				line += "\n  Nothing printed yet."
			}
		} else if job.IsFinished() {
			if job.Delivered {
				line += "; its report was delivered"
			} else {
				line += "; its report is on its way"
			}
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func (j *Jobs) log(job Job, cfg config.Config) (string, error) {
	if j.Provider == nil {
		return "", &JupyterError{"JupyterLab is off in the settings."}
	}
	bridge, err := j.Provider.Bridge(job, cfg)
	if err != nil {
		return "", err
	}
	return bridge.JobLog(job.ID, ProgressChars)
}
