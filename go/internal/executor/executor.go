// Package executor runs what the agent asks for (agent.Executor) on JupyterLab, the only runtime
// (G3): execute_python goes to a Chemotion kernel of its own (kernel.Runtime over a jupyter.Client),
// execute_jupyter to the conversation's notebook kernel (jupyter.Bridge), start_jupyter_job starts a
// background job (jobs.Jobs). The answers are the app's: AnswerText is RequestCard._answer_text.
//
// The user's confirmation is not here: the app (or the headless caller) passes a Decider, which
// returns the code to run (possibly edited) or the text of a rejection.
package executor

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/agent"
	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
	"github.com/StarmanMartin/ChemAssistent/go/internal/kernel"
	"github.com/StarmanMartin/ChemAssistent/go/internal/paths"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

// JupyterRequired is the text shown (and returned by New as an error) when no JupyterLab is set up:
// every snippet runs in a JupyterLab kernel since G3.
const JupyterRequired = "JupyterLab is required: ChemAssistent runs all code in a JupyterLab kernel. " +
	"Open the settings, tab JupyterLab, enter the URL and the token or password of a JupyterLab server " +
	"(Check it with \"Test JupyterLab\"), and try again."

// ErrJupyterRequired is JupyterRequired as an error.
var ErrJupyterRequired = errors.New(JupyterRequired)

// NoReleaseText is the failure when no chemotion_api release is known.
const NoReleaseText = "No chemotion_api release is chosen yet: choose the Chemotion version in the settings."

var errNoDirectory = errors.New("could not find the conversation's folder on the JupyterLab server")

// ConversationInfo says which conversation the executor serves.
type ConversationInfo struct {
	ID string
	// ExchangeDir is the local exchange folder; "" = history.ExchangeDir(ID).
	ExchangeDir string
}

// Decision is the answer of a Decider.
type Decision struct {
	// Run: go ahead with Code ("" = the model's code unchanged).
	Run  bool
	Code string
	// Answer is the text for the model when Run is false ("" = NotApprovedText).
	Answer string
}

// Decider is the user's card (or the headless approval function). It blocks until decided and
// returns Run=false with StoppedText when ctx is done.
type Decider func(ctx context.Context, req Request) Decision

// Options configure an Executor.
type Options struct {
	// Decide asks for confirmation; nil runs everything unchanged.
	Decide Decider
	// Jobs is the registry for background jobs; nil = no jobs (the job tool fails with a text).
	Jobs *jobs.Jobs
	// Bridge is the conversation's bridge when the window made it already; nil = a new one.
	Bridge *jupyter.Bridge
	// Tag is the chemotion_api release the Chemotion kernel installs and imports; "" = the one
	// recorded in Workspace (apiversions.InstalledTag).
	Tag string
	// Root is where releases live on the server ("" = kernel.DefaultRoot).
	Root string
	// Workspace is the assistant's workspace ("" = paths.WorkspaceDir()).
	Workspace string
	// LoadConfig reads the current settings for every run (credentials, timeout), like the app's
	// load_config(); nil = the config New got.
	LoadConfig func() (config.Config, error)
	// Logger gets problems that are not part of an answer; nil = slog.Default().
	Logger *slog.Logger
	// Checker runs the "readonly" auto-run check in a kernel that never runs snippets (owner T14);
	// the app passes one Checker for all conversations. nil = this Executor starts its own (never
	// the Chemotion kernel: a snippet there could switch the check off).
	Checker tools.ReadOnlyChecker
}

// runtime is kernel.Runtime as the Executor uses it (a fake in tests).
type runtime interface {
	Run(ctx context.Context, req kernel.Request) kernel.Result
	ReadOnly(ctx context.Context, code string) (bool, string, error)
	Close(ctx context.Context) error
}

// analysis is jupyter.Bridge as the Executor uses it (a fake in tests).
type analysis interface {
	Run(ctx context.Context, code, purpose string, timeout time.Duration) (*jupyter.RunOutcome, error)
	SyncUp(ctx context.Context) (jupyter.SyncResult, error)
	SyncDown(ctx context.Context) (jupyter.SyncResult, error)
	MarkLocal(files []string) error
	Close(ctx context.Context) error
}

// Executor is one conversation's runtime on JupyterLab. It implements agent.Executor.
type Executor struct {
	cfg  config.Config
	conv ConversationInfo
	opts Options
	log  *slog.Logger

	bridge *jupyter.Bridge
	lock   interface {
		Lock()
		Unlock()
	}
	local string
	ana   analysis
	// ensureFolder creates the conversation's folder on the server (replaced in tests).
	ensureFolder func(ctx context.Context) error
	// newRuntime starts the Chemotion kernel (replaced in tests).
	newRuntime func(ctx context.Context, cfg config.Config) (runtime, string, error)

	ownChecker *Checker // the Executor's own checker when Options.Checker is nil

	mu       sync.Mutex // guards rt, exchange, gone, ownChecker and the start of the Chemotion kernel
	rt       runtime
	exchange string // the conversation's folder on the server (a snippet's `exchange`)
	// gone says whether rt's kernel no longer exists on the server (culled, server restarted); nil =
	// unknown (set by startRuntime).
	gone func(ctx context.Context) bool
	// startedTag is the release of the last Chemotion kernel started (string; unset before the first):
	// what the snippets ran with, even when another release was installed since.
	startedTag atomic.Value
	// eln is the ELN (elnTarget) the last Chemotion snippet ran against: the config is read before every
	// run, so it may differ from the one the conversation started with.
	eln atomic.Value
}

type elnTarget struct {
	URL       string
	VerifyTLS bool
}

// ELN is the ELN URL and TLS setting the last Chemotion snippet ran with; ok is false before the first.
func (e *Executor) ELN() (url string, verifyTLS, ok bool) {
	t, ok := e.eln.Load().(elnTarget)
	return t.URL, t.VerifyTLS, ok
}

var _ agent.Executor = (*Executor)(nil)

// New makes the executor of one conversation. It returns ErrJupyterRequired when cfg has no
// JupyterLab. Nothing is started yet: the kernels start with the first request that needs them.
func New(cfg config.Config, conv ConversationInfo, opts Options) (*Executor, error) {
	if !cfg.Jupyter() {
		return nil, ErrJupyterRequired
	}
	if conv.ExchangeDir == "" {
		conv.ExchangeDir = history.ExchangeDir(conv.ID)
	}
	e := &Executor{cfg: cfg, conv: conv, opts: opts, log: opts.Logger}
	if e.log == nil {
		e.log = slog.Default()
	}
	bridge := opts.Bridge
	if bridge == nil {
		bridge = jupyter.NewBridge(cfg, conv.ID, conv.ExchangeDir)
	}
	e.bridge, e.lock, e.local, e.ana = bridge, bridge.Lock, bridge.LocalDir(), bridge
	e.newRuntime = e.startRuntime
	e.ensureFolder = func(ctx context.Context) error { return bridge.Client.EnsureDir(ctx, bridge.Folder()) }
	return e, nil
}

// Bridge is the conversation's JupyterLab bridge (notebook URL, exchange folder, sync).
func (e *Executor) Bridge() *jupyter.Bridge { return e.bridge }

// Execute implements agent.Executor: decide, run, answer.
func (e *Executor) Execute(ctx context.Context, purpose, code, target, tool string) string {
	req := Request{Purpose: purpose, Code: code, Target: target, Tool: tool}
	if e.opts.Decide != nil {
		d := e.opts.Decide(ctx, req)
		if !d.Run {
			if d.Answer == "" {
				return NotApprovedText
			}
			return d.Answer
		}
		if d.Code != "" && d.Code != code {
			req.OriginalCode, req.Code = code, d.Code
		}
	}
	if ctx.Err() != nil {
		return StoppedText
	}
	return AnswerText(req, e.Run(ctx, req))
}

// Run runs a decided request and returns what it produced (for the card; AnswerText turns
// it into the model's text). It never returns an error: a failure is a Result.
func (e *Executor) Run(ctx context.Context, req Request) Result {
	cfg := e.cfg
	if e.opts.LoadConfig != nil {
		var err error
		if cfg, err = e.opts.LoadConfig(); err != nil {
			return Failure(err.Error())
		}
	}
	var res Result
	switch req.Target {
	case TargetChemotion:
		res = e.runChemotion(ctx, cfg, req)
	case TargetJupyter:
		res = e.runJupyter(ctx, cfg, req)
	case TargetJob:
		res = e.runJob(req)
	default:
		return Failure(cannotRunText(req.Target))
	}
	res.Exchange = e.local
	return res
}

// ReadOnly reports whether code only reads (agent.looks_read_only) — in the checker kernel, never in
// the Chemotion kernel the snippets run in (owner T14). An error means "do not auto-run".
func (e *Executor) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	if e.opts.Checker != nil {
		return e.opts.Checker.ReadOnly(ctx, code)
	}
	e.mu.Lock()
	if e.ownChecker == nil {
		e.ownChecker = NewChecker(e.bridge.Client, e.cfg.JupyterFolder)
	}
	checker := e.ownChecker
	e.mu.Unlock()
	return checker.ReadOnly(ctx, code)
}

// Close shuts down both kernels (the Chemotion one and the notebook's), as the headless end of a
// conversation does. The first error is returned.
func (e *Executor) Close(ctx context.Context) error {
	first := e.CloseChemotion(ctx)
	e.mu.Lock()
	own := e.ownChecker
	e.ownChecker = nil
	e.mu.Unlock()
	if own != nil {
		if err := own.Close(ctx); err != nil && first == nil {
			first = err
		}
	}
	if err := e.ana.Close(ctx); err != nil && first == nil {
		first = err
	}
	return first
}

// CloseChemotion shuts down only the Chemotion kernel; the notebook's kernel stays for a resumed
// conversation (as the app leaves it when a window closes).
func (e *Executor) CloseChemotion(ctx context.Context) error {
	e.mu.Lock()
	rt := e.rt
	e.rt, e.gone = nil, nil
	e.mu.Unlock()
	if rt == nil {
		return nil
	}
	return rt.Close(ctx)
}

// chemotion starts the Chemotion kernel once and returns its runtime and the conversation's folder on
// the server.
func (e *Executor) chemotion(ctx context.Context) (runtime, string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rt != nil {
		return e.rt, e.exchange, nil
	}
	rt, exchange, err := e.newRuntime(ctx, e.cfg)
	if err != nil {
		return nil, "", err
	}
	e.rt, e.exchange = rt, exchange
	return rt, exchange, nil
}

// dropIfGone forgets rt when its kernel no longer exists on the server (an idle culler or a restart of
// JupyterLab removed it): otherwise every later request would fail on the missing kernel. The next
// request starts a new session. It says whether it dropped rt.
func (e *Executor) dropIfGone(ctx context.Context, rt runtime) bool {
	e.mu.Lock()
	gone := e.gone
	current := e.rt == rt
	e.mu.Unlock()
	if !current || gone == nil || !gone(ctx) {
		return false
	}
	e.mu.Lock()
	if e.rt != rt {
		e.mu.Unlock()
		return false
	}
	e.rt, e.gone = nil, nil
	e.mu.Unlock()
	_ = rt.Close(ctx) // closes the session that may be left
	return true
}

// release is the chemotion_api tag the kernel gets.
func (e *Executor) release() string {
	if e.opts.Tag != "" {
		return e.opts.Tag
	}
	workspace := e.opts.Workspace
	if workspace == "" {
		workspace = paths.WorkspaceDir()
	}
	return apiversions.InstalledTag(workspace)
}

// ReleaseDir is chemotion_api's folder on the Jupyter server for this conversation (as
// kernel.Runtime.ReleaseDir: "~/…"): the release of the running Chemotion kernel, else the one the
// next kernel gets; "" when no release is chosen.
func (e *Executor) ReleaseDir() string {
	tag, _ := e.startedTag.Load().(string)
	if tag == "" {
		tag = e.release()
	}
	if tag == "" {
		return ""
	}
	root := e.opts.Root
	if root == "" {
		root = kernel.DefaultRoot
	}
	return strings.TrimRight(root, "/") + "/" + tag
}

// ChemotionNotebook is the notebook of the Chemotion kernel's session, below the conversation's
// jobs/ folder (never synced, so the exchange folder stays clean).
func (e *Executor) chemotionNotebook() string {
	return e.bridge.Folder() + "/" + jupyter.JobsFolder + "/chemotion.ipynb"
}

// startRuntime opens a session of its own (a private kernel namespace) and wraps it in a Runtime.
func (e *Executor) startRuntime(ctx context.Context, cfg config.Config) (runtime, string, error) {
	tag := e.release()
	if tag == "" {
		return nil, "", errors.New(NoReleaseText)
	}
	client := e.bridge.Client
	jobsDir := e.bridge.Folder() + "/" + jupyter.JobsFolder
	if err := client.EnsureDir(ctx, jobsDir); err != nil {
		return nil, "", err
	}
	notebook := e.chemotionNotebook()
	m, err := client.Get(ctx, notebook, false, "")
	if err != nil {
		return nil, "", err
	}
	if m == nil {
		err := client.WriteNotebook(ctx, notebook, map[string]any{
			"cells": []map[string]any{{"cell_type": "markdown", "metadata": map[string]any{}, "source": "# ChemAssistent's Chemotion kernel\n\n" +
				"The assistant's Chemotion code (execute_python) runs in the kernel of this notebook. It is not meant to be edited."}},
			"metadata": map[string]any{
				"kernelspec":    map[string]any{"name": jupyter.KernelName, "display_name": "Python 3", "language": "python"},
				"language_info": map[string]any{"name": "python"}},
			"nbformat": 4, "nbformat_minor": 5})
		if err != nil {
			return nil, "", err
		}
	}
	id, err := client.Session(ctx, notebook)
	if err != nil {
		return nil, "", err
	}
	adapter := &kernelAdapter{client: client, id: id, notebook: notebook}
	exchange, err := adapter.startDirectory(ctx)
	if err != nil {
		_ = adapter.Shutdown(context.WithoutCancel(ctx))
		return nil, "", err
	}
	wait := time.Duration(cfg.RestartWait) * time.Second
	e.gone = func(ctx context.Context) bool { // e.mu is held by chemotion()
		_, exists, err := client.KernelState(ctx, id)
		return err == nil && !exists
	}
	e.startedTag.Store(tag)
	return kernel.New(adapter, kernel.Options{Tag: tag, Root: e.opts.Root, RestartWait: wait}), exchange, nil
}

func timeoutOf(cfg config.Config) time.Duration {
	return time.Duration(cfg.ExecutionTimeout) * time.Second
}

// runChemotion is Execution.run for the Chemotion kernel: the exchange folder goes up before and
// comes down after the snippet (the snippet's `exchange` is the conversation's folder on the
// server), and a `result` is saved there as chemotion_result_<n>.json.
func (e *Executor) runChemotion(ctx context.Context, cfg config.Config, req Request) Result {
	e.eln.Store(elnTarget{URL: cfg.URL, VerifyTLS: cfg.VerifyTLS})
	rt, exchange, err := e.chemotion(ctx)
	if err != nil {
		return Failure(err.Error())
	}
	e.lock.Lock()
	defer e.lock.Unlock()
	if err := os.MkdirAll(e.local, 0o755); err != nil {
		return Failure(err.Error())
	}
	bg := context.WithoutCancel(ctx)
	if err := e.ensureFolder(bg); err != nil {
		return Failure(err.Error())
	}
	up, err := e.ana.SyncUp(bg)
	if err != nil {
		return Failure(err.Error())
	}
	kres := rt.Run(ctx, kernel.Request{URL: cfg.URL, User: cfg.User, Password: cfg.Password, Token: cfg.ChemotionToken,
		VerifyTLS: cfg.VerifyTLS, Code: req.Code, Exchange: exchange, Timeout: timeoutOf(cfg)})
	res := Result{OK: kres.OK, Stdout: kres.Stdout, Result: kres.Result, Error: kres.Error, NewKernel: kres.NewKernel,
		Uploaded: up.Files, Notes: up.Notes}
	if !kres.OK && e.dropIfGone(bg, rt) {
		res.Notes = append(res.Notes, "The Chemotion kernel was gone from JupyterLab (shut down for idleness, or "+
			"JupyterLab restarted); the next run starts a new one.")
	}
	down, err := e.ana.SyncDown(bg)
	if err != nil {
		res.Notes = append(res.Notes, fmt.Sprintf("The exchange folder could not be copied from JupyterLab: %v", err))
	} else {
		res.Downloaded = down.Files
		res.Notes = append(res.Notes, down.Notes...)
	}
	if res.OK && hasResult(res.Result) {
		if text, err := pyDumps(res.Result); err == nil {
			path := FreeName(e.local, "chemotion_result_%d.json")
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				e.log.Warn("Could not save the result", "folder", e.local, "error", err)
			} else {
				res.Saved = []string{filepath.Base(path)}
			}
		}
	}
	return res
}

// runJupyter is JupyterExecution.run: the notebook's kernel; figures are saved as figure_<n>.png.
func (e *Executor) runJupyter(ctx context.Context, cfg config.Config, req Request) Result {
	out, err := e.ana.Run(ctx, req.Code, req.Purpose, timeoutOf(cfg))
	if err != nil {
		var je *jupyter.JupyterError
		if !errors.As(err, &je) {
			e.log.Warn("JupyterLab run failed", "error", err)
		}
		return Failure(err.Error())
	}
	res := Result{OK: out.OK, Stdout: out.Stdout, Value: out.Result, HasValue: out.HasResult, Error: out.Error,
		NewKernel: out.NewKernel, Images: out.Images, Uploaded: out.Uploaded, Downloaded: out.Downloaded,
		Notes: out.Notes, NotebookURL: out.NotebookURL}
	var saved []string
	for _, image := range out.Images {
		data, err := base64.StdEncoding.DecodeString(image)
		if err != nil {
			e.log.Warn("Could not save a figure", "error", err)
			continue
		}
		path := FreeName(e.local, "figure_%d.png")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			e.log.Warn("Could not save a figure", "error", err)
			continue
		}
		saved = append(saved, path)
		res.Figures = append(res.Figures, filepath.Base(path))
	}
	if len(saved) > 0 {
		if err := e.ana.MarkLocal(saved); err != nil {
			e.log.Warn("Could not record the figures", "error", err)
		}
	}
	return res
}

// runJob is JobExecution.run: only the start; the report arrives later.
func (e *Executor) runJob(req Request) Result {
	if e.opts.Jobs == nil {
		return Failure("Background jobs are not available here.")
	}
	started, err := e.opts.Jobs.StartJob(e.bridge, e.conv.ID, req.Code, req.Purpose)
	if err != nil {
		return Failure(err.Error())
	}
	return Result{OK: true, Job: started.Job.ID, NotebookURL: started.Job.NotebookURL, Uploaded: started.Uploaded, Notes: started.Notes}
}

// FreeName is the first folder/pattern with n = 1, 2, ... that does not exist (app.free_name); the
// folder is created. pattern holds one %d.
func FreeName(folder, pattern string) string {
	_ = os.MkdirAll(folder, 0o755)
	for n := 1; ; n++ {
		path := filepath.Join(folder, fmt.Sprintf(pattern, n))
		if _, err := os.Lstat(path); err != nil {
			return path
		}
	}
}

// unquoteJSON is the text of a JSON string (or the raw text when it is none).
func unquoteJSON(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return strings.TrimSpace(string(raw))
	}
	return s
}
