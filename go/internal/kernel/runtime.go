package kernel

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Defaults of Options.
const (
	// DefaultRoot is where releases live on the Jupyter server (T1); the
	// kernel expands the "~", so it is the server user's home.
	DefaultRoot = "~/.chemassistent/chemotionapi"
	// DefaultTimeout is config's execution_timeout default (seconds).
	DefaultTimeout = 300 * time.Second
	// DefaultRestartWait is config's restart_wait default (T3): how long a
	// kernel gets to react to an interrupt before it is restarted.
	DefaultRestartWait = 15 * time.Second

	setupLimit     = 2 * time.Minute
	loginLimit     = 2 * time.Minute
	defineLimit    = 2 * time.Minute
	provisionLimit = 20 * time.Minute
	helperLimit    = time.Minute
	apirefLimit    = 5 * time.Minute
	restartLimit   = 2 * time.Minute
	interruptLimit = 30 * time.Second
	unwindLimit    = 5 * time.Second
	pipTimeoutSecs = 900
)

var tagPattern = regexp.MustCompile(`^v\d{3,}[0-9A-Za-z._]*$`)

// PipVersion maps a release tag to the PyPI version: v402.0.1 -> 402.0.1.
func PipVersion(tag string) string { return strings.TrimPrefix(tag, "v") }

// Options configure a Runtime.
type Options struct {
	// Tag is the chemotion_api release (v402.0.1) every snippet runs against.
	Tag string
	// Root is the release folder on the server; "" = DefaultRoot.
	Root string
	// RestartWait is how long an interrupted kernel gets before it is
	// restarted (T3, config's restart_wait); 0 = DefaultRestartWait.
	RestartWait time.Duration
}

// Request is one confirmed snippet (chemotion_runner.py's stdin).
type Request struct {
	URL       string
	User      string
	Password  string
	Token     string // the ELN API token, tried before user/password (D2)
	VerifyTLS bool
	Code      string
	// Exchange is the conversation's exchange folder on the server (the
	// snippet's `exchange` Path); "" = none.
	Exchange string
	// Timeout is execution_timeout; 0 = DefaultTimeout.
	Timeout time.Duration
}

// Result is chemotion_runner.py's answer {ok, stdout, result, error}.
type Result struct {
	OK     bool
	Stdout string
	// Result is the snippet's `result` made JSON-safe (to_jsonable); "null" when it set none.
	Result json.RawMessage
	Error  string
	// NewKernel: the kernel was restarted (by us after a timeout, or behind
	// our back): variables of earlier runs are gone (app's `new_kernel`).
	NewKernel bool
}

// ProvisionInfo says how a release got onto the server.
type ProvisionInfo struct {
	Cached  bool
	Target  string
	Python  string
	Seconds float64
}

// Info is what the kernel reports after importing the release.
type Info struct {
	Python      string
	DistVersion string
	LibMagic    bool
}

// SyntaxError is CheckCode's answer for code that does not parse.
type SyntaxError struct{ Msg string }

func (e *SyntaxError) Error() string { return e.Msg }

// errStale: a function the app defined is gone, i.e. the kernel was restarted
// behind our back.
var errStale = errors.New("the kernel forgot what was defined in it")

// Runtime is one Chemotion kernel for one chemotion_api release. All methods
// take a lock: one call at a time (a Run holds it until the snippet ends).
type Runtime struct {
	k    Kernel
	opts Options

	mu          sync.Mutex
	defined     map[string]bool
	provisioned bool
	ready       bool
	info        Info
}

// New makes a Runtime on k.
func New(k Kernel, opts Options) *Runtime {
	if opts.Root == "" {
		opts.Root = DefaultRoot
	}
	if opts.RestartWait <= 0 {
		opts.RestartWait = DefaultRestartWait
	}
	return &Runtime{k: k, opts: opts, defined: map[string]bool{}}
}

// ReleaseDir is the release's folder on the server.
func (r *Runtime) ReleaseDir() string { return strings.TrimRight(r.opts.Root, "/") + "/" + r.opts.Tag }

// Close shuts the kernel down.
func (r *Runtime) Close(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resetState()
	return r.k.Shutdown(ctx)
}

// resetState forgets everything that lived in the kernel (mu held).
func (r *Runtime) resetState() {
	r.defined = map[string]bool{}
	r.ready = false
}

// --- executing with timeout / interrupt / restart ---------------------------

type outcome struct {
	reply     Reply
	err       error
	stopped   string // the text for the user when we interrupted
	restarted bool
	restart   error // the restart's own error
}

func seconds(d time.Duration) string { return strconv.FormatFloat(d.Seconds(), 'f', 0, 64) }

// exec runs code in the kernel. After `limit` (or when ctx is done) the kernel
// is interrupted; one that does not react within RestartWait is restarted
// (and everything defined in it is forgotten).
func (r *Runtime) exec(ctx context.Context, code string, opts ExecOptions, limit time.Duration) outcome {
	runCtx, cancelRun := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRun()
	type done struct {
		reply Reply
		err   error
	}
	finished := make(chan done, 1)
	go func() {
		reply, err := r.k.Execute(runCtx, code, opts)
		finished <- done{reply, err}
	}()
	var timer <-chan time.Time
	if limit > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		timer = t.C
	}
	var stopped string
	select {
	case d := <-finished:
		return outcome{reply: d.reply, err: d.err}
	case <-ctx.Done():
		stopped = "Cancelled by the user."
	case <-timer:
		stopped = fmt.Sprintf("Stopped after %s s (execution_timeout).", seconds(limit))
	}
	ictx, cancel := context.WithTimeout(context.WithoutCancel(ctx), interruptLimit)
	_ = r.k.Interrupt(ictx)
	cancel()
	wait := time.NewTimer(r.opts.RestartWait)
	defer wait.Stop()
	select {
	case d := <-finished:
		return outcome{reply: d.reply, err: d.err, stopped: stopped}
	case <-wait.C:
	}
	cancelRun()
	select {
	case <-finished:
	case <-time.After(unwindLimit):
	}
	rctx, cancelRestart := context.WithTimeout(context.WithoutCancel(ctx), restartLimit)
	defer cancelRestart()
	err := r.k.Restart(rctx)
	r.resetState()
	return outcome{stopped: stopped, restarted: true, restart: err}
}

// stoppedText is the agent's text for an execution we had to end.
func (r *Runtime) stoppedText(o outcome) string {
	text := o.stopped
	if o.restarted {
		text += fmt.Sprintf(" The kernel did not react to the interrupt within %s s and was restarted.",
			seconds(r.opts.RestartWait))
		if o.restart != nil {
			text += "\nRestarting the kernel failed: " + o.restart.Error()
		}
	}
	return text
}

// define sends a py/ file once per kernel life.
func (r *Runtime) define(ctx context.Context, file string) error {
	if r.defined[file] {
		return nil
	}
	o := r.exec(ctx, PySource(file), ExecOptions{Silent: true}, defineLimit)
	switch {
	case o.stopped != "":
		return fmt.Errorf("defining %s in the kernel did not finish: %s", file, r.stoppedText(o))
	case o.err != nil:
		return o.err
	case !o.reply.OK():
		return fmt.Errorf("defining %s in the kernel failed: %s", file, replyError(o.reply))
	}
	r.defined[file] = true
	return nil
}

func replyError(rep Reply) string {
	if rep.Error == nil {
		return "status " + rep.Status
	}
	if rep.Error.Name == "" {
		return rep.Error.Value
	}
	return rep.Error.Name + ": " + rep.Error.Value
}

// answer is a kernel function's JSON answer plus how the call ended.
type answer struct {
	raw json.RawMessage // nil: the call was stopped before it answered
	out outcome
}

// call runs function(args...) in the kernel (silent, answer as JSON). A
// function that is not defined (kernel restarted) gives errStale.
func (r *Runtime) call(ctx context.Context, limit time.Duration, function string, args ...any) (answer, error) {
	o := r.exec(ctx, callCell(function, args...), ExecOptions{Silent: true, UserExpressions: replyExpressions}, limit)
	if o.err != nil && o.stopped == "" && !o.restarted {
		return answer{out: o}, o.err
	}
	if o.restarted {
		return answer{out: o}, nil
	}
	expr, ok := o.reply.UserExpressions["r"]
	raw, hasJSON := expr.Data["application/json"]
	if !ok || !hasJSON {
		if o.stopped != "" {
			return answer{out: o}, nil
		}
		switch {
		case ok && expr.Status == "error":
			return answer{out: o}, fmt.Errorf("no answer from the kernel: %s: %s", expr.ErrName, expr.ErrValue)
		case !o.reply.OK():
			return answer{out: o}, fmt.Errorf("the kernel call failed: %s", replyError(o.reply))
		}
		return answer{out: o}, errors.New("the kernel gave no answer")
	}
	var head struct {
		Ename string `json:"ename"`
	}
	if json.Unmarshal(raw, &head) == nil && head.Ename == "NameError" {
		return answer{out: o}, errStale
	}
	return answer{raw: raw, out: o}, nil
}

// callMap is call for helpers whose answer is {ok, ...}: a stopped call is an error.
func (r *Runtime) callMap(ctx context.Context, limit time.Duration, function string, args ...any) (map[string]any, error) {
	a, err := r.call(ctx, limit, function, args...)
	if err != nil {
		return nil, err
	}
	if a.raw == nil {
		return nil, fmt.Errorf("%s did not finish: %s", function, r.stoppedText(a.out))
	}
	var m map[string]any
	if err := json.Unmarshal(a.raw, &m); err != nil {
		return nil, fmt.Errorf("the kernel's answer is no JSON object: %w", err)
	}
	return m, nil
}

// retry runs fn; when the kernel turns out to have been restarted behind our
// back it forgets the state and runs fn once more. The bool says it did.
func (r *Runtime) retry(fn func() error) (bool, error) {
	err := fn()
	if !errors.Is(err, errStale) {
		return false, err
	}
	r.resetState()
	err = fn()
	if errors.Is(err, errStale) {
		err = errors.New("the kernel keeps losing what is defined in it (is it crashing?)")
	}
	return true, err
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func isOK(m map[string]any) bool {
	ok, _ := m["ok"].(bool)
	return ok
}

// --- provisioning, setup, login ----------------------------------------------

func (r *Runtime) checkTag() error {
	if !tagPattern.MatchString(r.opts.Tag) {
		return fmt.Errorf("%q is no chemotionapi version (they start with v and three digits)", r.opts.Tag)
	}
	return nil
}

// Provision installs the release into <Root>/<Tag> from inside the kernel
// (pip --target, T1); a release that is there already costs one round trip.
func (r *Runtime) Provision(ctx context.Context) (ProvisionInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var info ProvisionInfo
	_, err := r.retry(func() (err error) { info, err = r.provision(ctx); return })
	return info, err
}

func (r *Runtime) provision(ctx context.Context) (ProvisionInfo, error) {
	if err := r.checkTag(); err != nil {
		return ProvisionInfo{}, err
	}
	if err := r.define(ctx, "provision.py"); err != nil {
		return ProvisionInfo{}, err
	}
	m, err := r.callMap(ctx, provisionLimit, "_ca_provision", r.opts.Root, r.opts.Tag, PipVersion(r.opts.Tag), pipTimeoutSecs)
	if err != nil {
		return ProvisionInfo{}, err
	}
	if !isOK(m) {
		if text := PythonTooOld(r.opts.Tag, str(m, "python"), str(m, "error")); text != "" {
			return ProvisionInfo{}, errors.New(text)
		}
		return ProvisionInfo{}, fmt.Errorf("Installing chemotion_api %s in JupyterLab failed: %s", r.opts.Tag, str(m, "error"))
	}
	r.provisioned = true
	cached, _ := m["cached"].(bool)
	secs, _ := m["seconds"].(float64)
	return ProvisionInfo{Cached: cached, Target: str(m, "target"), Python: str(m, "python"), Seconds: secs}, nil
}

// Prepare provisions (once), defines the runner in the kernel and imports
// chemotion_api from the release folder (once per kernel life). No login.
func (r *Runtime) Prepare(ctx context.Context) (Info, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.retry(func() error { return r.prepare(ctx) })
	return r.info, err
}

func (r *Runtime) prepare(ctx context.Context) error {
	if r.ready {
		return nil
	}
	if !r.provisioned {
		if _, err := r.provision(ctx); err != nil {
			return err
		}
	}
	if err := r.define(ctx, "preamble.py"); err != nil {
		return err
	}
	m, err := r.callMap(ctx, setupLimit, "_ca_setup", r.ReleaseDir())
	if err != nil {
		return err
	}
	if !isOK(m) {
		if other, _ := m["other_release"].(bool); other {
			// A kernel that outlived a change of the release (a continued conversation): a module
			// cannot be unloaded, so the kernel starts anew and the retry sets it up again.
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restartLimit)
			err := r.k.Restart(rctx)
			cancel()
			r.resetState()
			if err != nil {
				return fmt.Errorf("%s; restarting the kernel failed: %v", str(m, "error"), err)
			}
			return errStale
		}
		return errors.New(str(m, "error"))
	}
	r.info = Info{Python: str(m, "python"), DistVersion: str(m, "dist_version")}
	r.info.LibMagic, _ = m["libmagic"].(bool)
	r.ready = true
	return nil
}

// loginPayload is what _ca_login gets (base64 JSON, in a silent request). The kernel keeps only the
// fingerprint, never the credentials (it logs in again when the fingerprint changes).
func loginPayload(req Request) string {
	b, _ := json.Marshal(map[string]any{"url": req.URL, "user": req.User, "password": req.Password,
		"token": req.Token, "verify_tls": req.VerifyTLS, "fingerprint": fingerprint(req)})
	return base64Std(b)
}

// fingerprintKey is a random key of this process: the fingerprint the kernel keeps is an HMAC with it,
// so a snippet that reads it cannot test passwords against it (a plain hash could be brute-forced).
var fingerprintKey = func() []byte {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		panic("no random source: " + err.Error()) // crypto/rand does not fail on supported systems
	}
	return key
}()

// fingerprint identifies a set of credentials: HMAC-SHA256 under fingerprintKey.
func fingerprint(req Request) string {
	mac := hmac.New(sha256.New, fingerprintKey)
	tls := "false"
	if req.VerifyTLS {
		tls = "true"
	}
	mac.Write([]byte(strings.Join([]string{req.URL, req.User, req.Password, req.Token, tls}, "\x00")))
	return hex.EncodeToString(mac.Sum(nil))
}

// --- running snippets --------------------------------------------------------

// Run executes one snippet in a fresh namespace (`instance`, and `exchange`
// when the request names one), like chemotion_runner.py: the credentials are
// sent with every Run (the kernel keeps only the app's HMAC fingerprint and logs in when it
// changed or the session expired). After
// Request.Timeout (or when ctx is cancelled) the kernel is interrupted and,
// when it ignores that for RestartWait, restarted; the next Run logs in again.
// Every failure is a Result with chemotion_runner.py's texts, never an error.
func (r *Runtime) Run(ctx context.Context, req Request) Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	limit := req.Timeout
	if limit <= 0 {
		limit = DefaultTimeout
	}
	var res Result
	behind, err := r.retry(func() error {
		var err error
		res, err = r.runOnce(ctx, req, limit)
		return err
	})
	if err != nil {
		return Result{Error: err.Error(), NewKernel: behind}
	}
	res.NewKernel = res.NewKernel || behind
	return res
}

func (r *Runtime) runOnce(ctx context.Context, req Request, limit time.Duration) (Result, error) {
	if req.URL == "" {
		return Result{Error: "Chemotion is not configured: set the URL, user and password in the settings."}, nil
	}
	if err := r.prepare(ctx); err != nil {
		if errors.Is(err, errStale) {
			return Result{}, err
		}
		return Result{Error: err.Error()}, nil
	}
	{
		// The credentials go to the kernel with every snippet, silent and history-less. The kernel
		// keeps only their hash: it logs in again when that changed or the ELN dropped the session.
		a, err := r.call(ctx, loginLimit, "_ca_login", loginPayload(req))
		if err != nil {
			return failure(err), errIfStale(err)
		}
		if a.raw == nil || a.out.stopped != "" { // stopped: the user's text, not "call failed: KeyboardInterrupt"
			return Result{Error: r.stoppedText(a.out), NewKernel: a.out.restarted}, nil
		}
		var m map[string]any
		if err := json.Unmarshal(a.raw, &m); err != nil || !isOK(m) {
			text := str(m, "error")
			if text == "" {
				text = "Login to Chemotion failed: the kernel's answer was not understood."
			}
			return Result{Error: text}, nil
		}
	}
	payload, _ := json.Marshal(map[string]any{"code": req.Code, "exchange": req.Exchange})
	a, err := r.call(ctx, limit, "_ca_run", base64Std(payload))
	if err != nil {
		return failure(err), errIfStale(err)
	}
	if a.raw == nil { // stopped before the snippet's own answer
		return Result{Error: r.stoppedText(a.out), NewKernel: a.out.restarted}, nil
	}
	var out struct {
		OK     bool            `json:"ok"`
		Stdout string          `json:"stdout"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(a.raw, &out); err != nil {
		return Result{Error: "The kernel's answer was not understood: " + err.Error()}, nil
	}
	if len(out.Result) == 0 {
		out.Result = json.RawMessage("null")
	}
	res := Result{OK: out.OK, Stdout: out.Stdout, Result: out.Result, Error: out.Error}
	if a.out.stopped != "" { // the interrupt ended it: the user's text, not the KeyboardInterrupt's traceback
		res.OK, res.Result, res.Error = false, json.RawMessage("null"), a.out.stopped
	}
	return res, nil
}

func failure(err error) Result {
	if errors.Is(err, errStale) {
		return Result{}
	}
	return Result{Error: err.Error()}
}

func errIfStale(err error) error {
	if errors.Is(err, errStale) {
		return err
	}
	return nil
}

// --- the other helpers -------------------------------------------------------

// ReadOnly is agent.looks_read_only(code), run in the kernel: (true, "") when
// the snippet only reads, else (false, why). The error is a transport problem.
func (r *Runtime) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_, err := r.retry(func() (err error) {
		if err = r.define(ctx, "readonly.py"); err != nil {
			return err
		}
		m, err = r.callMap(ctx, helperLimit, "_ca_readonly", b64(code))
		return err
	})
	if err != nil {
		return false, "", err
	}
	return isOK(m), str(m, "reason"), nil
}

// CheckCode is training's ast.parse check, run in the kernel: nil when the
// code parses, a *SyntaxError when not, another error when the kernel failed.
func (r *Runtime) CheckCode(ctx context.Context, code string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_, err := r.retry(func() (err error) {
		if err = r.define(ctx, "codecheck.py"); err != nil {
			return err
		}
		m, err = r.callMap(ctx, helperLimit, "_ca_codecheck", b64(code))
		return err
	})
	if err != nil {
		return err
	}
	if !isOK(m) {
		return &SyntaxError{Msg: str(m, "error")}
	}
	return nil
}

// APIReference builds CHEMOTION_API.md for the release: docs maps
// "docs/<name>.rst" to the release's reST files (downloaded by the app), the
// docstrings come from the chemotion_api the kernel imported.
func (r *Runtime) APIReference(ctx context.Context, docs map[string]string) (string, error) {
	payload, err := docsPayload(docs)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_, err = r.retry(func() error {
		if err := r.prepare(ctx); err != nil {
			return err
		}
		if err := r.define(ctx, "apiref.py"); err != nil {
			return err
		}
		var err error
		m, err = r.callMap(ctx, apirefLimit, "_ca_apiref", payload, r.opts.Tag)
		return err
	})
	if err != nil {
		return "", err
	}
	if !isOK(m) {
		return "", fmt.Errorf("building the API reference failed: %s", str(m, "error"))
	}
	return str(m, "markdown"), nil
}

var requiresPython = regexp.MustCompile(`Requires-Python >=\s*(\d+\.\d+)`)

// PythonTooOld turns pip's "Requires-Python" refusal into what the user can do about it: the kernel
// of their JupyterLab runs an older Python than the chemotion_api release needs (found with a real
// server on Python 3.13 while every release needs 3.14). "" when pip failed for another reason.
func PythonTooOld(tag, kernelPython, pipError string) string {
	m := requiresPython.FindStringSubmatch(pipError)
	if m == nil || !strings.Contains(pipError, "No matching distribution") {
		return ""
	}
	have := kernelPython
	if have == "" {
		have = "an older version"
	}
	return fmt.Sprintf("chemotion_api %s needs Python %s or newer, but the kernel of your JupyterLab runs Python %s. "+
		"Give that JupyterLab a Python %s kernel (as its default kernel \"python3\"), or use the app's own "+
		"JupyterLab container: run the app's program with `jupyter-container start` (Linux: "+
		"`~/.local/share/chem-assistent-go/chem-assistent jupyter-container start`, Windows: "+
		"`%%LOCALAPPDATA%%\\ChemAssistentGo\\chem-assistent-console.exe jupyter-container start`; needs Docker "+
		"or Podman; it sets the JupyterLab URL and token in the settings).", tag, m[1], have, m[1])
}

// --- the MCP tool catalog (chemotion_api >= 402.1.0) ---------------------------

// ErrNoCatalog: the release has no chemotion_api.mcp.catalog (before v402.1.0).
var ErrNoCatalog = errors.New("this chemotion_api release has no MCP catalog")

// ToolError is the catalog refusing a call: unknown tool or arguments that do not match the schema.
type ToolError struct{ Msg string }

func (e *ToolError) Error() string { return e.Msg }

// CatalogError is the catalog's own failure, answered by a working kernel (a broken release or
// template, a failed import of the catalog): the kernel is fine, the call is not.
type CatalogError struct{ Msg string }

func (e *CatalogError) Error() string { return e.Msg }

// MCPTool is one tool of the catalog (minimum and extended ones alike).
type MCPTool struct {
	Name, Description string
	InputSchema       map[string]any
	Effect            string // "read" | "write" | "destructive"
	Extended          bool
}

// MCPTools lists every tool of the release's catalog, sorted by name. ErrNoCatalog when the release
// has none. No login.
func (r *Runtime) MCPTools(ctx context.Context) ([]MCPTool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_, err := r.retry(func() (err error) {
		if err = r.prepare(ctx); err != nil {
			return err
		}
		if err = r.define(ctx, "mcpcatalog.py"); err != nil {
			return err
		}
		m, err = r.callMap(ctx, setupLimit, "_ca_mcp_tools")
		return err
	})
	if err != nil {
		return nil, err
	}
	if !isOK(m) {
		return nil, catalogFailure(m)
	}
	raw, _ := json.Marshal(m["tools"])
	var list []struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"input_schema"`
		Effect      string         `json:"effect"`
		Extended    bool           `json:"extended"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("the kernel's tool list was not understood: %w", err)
	}
	tools := make([]MCPTool, len(list))
	for i, t := range list {
		tools[i] = MCPTool{Name: t.Name, Description: t.Description, InputSchema: t.InputSchema, Effect: t.Effect, Extended: t.Extended}
	}
	return tools, nil
}

// MCPRender renders one tool call into Python source. extended says whether the extended tools are on
// (an extended tool is unknown while they are off). A *ToolError for an unknown tool or invalid
// arguments, ErrNoCatalog for a release without catalog. No login, nothing is executed.
func (r *Runtime) MCPRender(ctx context.Context, name string, args map[string]any, extended bool) (string, error) {
	payload, err := json.Marshal(map[string]any{"name": name, "arguments": args})
	if err != nil {
		return "", err
	}
	ext := 0
	if extended {
		ext = 1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var m map[string]any
	_, err = r.retry(func() (err error) {
		if err = r.prepare(ctx); err != nil {
			return err
		}
		if err = r.define(ctx, "mcpcatalog.py"); err != nil {
			return err
		}
		m, err = r.callMap(ctx, helperLimit, "_ca_mcp_render", base64Std(payload), ext)
		return err
	})
	if err != nil {
		return "", err
	}
	if !isOK(m) {
		return "", catalogFailure(m)
	}
	return str(m, "source"), nil
}

func catalogFailure(m map[string]any) error {
	if no, _ := m["no_catalog"].(bool); no {
		return ErrNoCatalog
	}
	if te, _ := m["tool_error"].(bool); te {
		return &ToolError{Msg: str(m, "error")}
	}
	if s := str(m, "error"); s != "" {
		return &CatalogError{Msg: s}
	}
	return &CatalogError{Msg: "the kernel's catalog answer was not understood"}
}
