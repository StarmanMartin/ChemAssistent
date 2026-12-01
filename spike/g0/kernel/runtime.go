package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed py/*.py
var pyFiles embed.FS

func pySource(name string) string {
	b, err := pyFiles.ReadFile("py/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ELN holds the Chemotion login the kernel gets. It is only ever sent
// base64-encoded inside a silent, history-less execute_request.
type ELN struct {
	URL       string
	User      string
	Password  string
	Token     string // if set, Instance.login_token is used (D2)
	VerifyTLS bool
}

func (e ELN) payload() string {
	m := map[string]any{"url": e.URL, "verify_tls": e.VerifyTLS}
	if e.Token != "" {
		m["token"] = e.Token
	} else {
		m["user"], m["password"] = e.User, e.Password
	}
	b, _ := json.Marshal(m)
	return base64.StdEncoding.EncodeToString(b)
}

// pyStr is a Python string literal (Go's escapes are valid Python ones).
func pyStr(s string) string { return strconv.QuoteToASCII(s) }

// Timings are the numbers the demo prints.
type Timings map[string]time.Duration

// Runtime is one Chemotion kernel: a session on the Jupyter server for one
// chemotion_api release.
type Runtime struct {
	C       *Client
	Folder  string // remote folder (kernel cwd)
	Root    string // release root on the server, e.g. ~/.chemassistent/chemotionapi
	Tag     string // v402.0.0
	Name    string
	ELN     ELN
	T       Timings
	session string
	kernel  string
	nb      string
	defined map[string]bool
	ready   bool
	// Info from _ca_setup: versions, libmagic, python.
	Info map[string]any
}

func NewRuntime(c *Client, folder, root, tag, name string, eln ELN) *Runtime {
	return &Runtime{C: c, Folder: folder, Root: root, Tag: tag, Name: name, ELN: eln, T: Timings{}, defined: map[string]bool{}}
}

func (r *Runtime) KernelID() string { return r.kernel }

// PipVersion maps a release tag to the PyPI version: v402.0.0 -> 402.0.0.
func PipVersion(tag string) string { return strings.TrimPrefix(tag, "v") }

func (r *Runtime) ReleaseDir() string { return r.Root + "/" + r.Tag }

const emptyNotebook = `{"cells":[],"metadata":{},"nbformat":4,"nbformat_minor":5}`

// Start creates the folder and notebook and starts the session's kernel.
func (r *Runtime) Start(ctx context.Context) error {
	t0 := time.Now()
	if err := r.C.EnsureDir(ctx, r.Folder); err != nil {
		return err
	}
	r.nb = r.Folder + "/" + r.Name + ".ipynb"
	var nb map[string]any
	_ = json.Unmarshal([]byte(emptyNotebook), &nb)
	if _, _, err := r.C.Request(ctx, "PUT", "api/contents/"+quotePath(r.nb), map[string]any{"type": "notebook", "format": "json", "content": nb}, false); err != nil {
		return err
	}
	sid, kid, err := r.C.Session(ctx, r.nb)
	if err != nil {
		return err
	}
	r.session, r.kernel = sid, kid
	if err := r.C.WaitReady(ctx, kid, 60*time.Second); err != nil {
		return err
	}
	r.T["kernel start"] = time.Since(t0)
	return nil
}

// Close shuts the kernel down and removes the scratch notebook (always call it).
func (r *Runtime) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if r.session != "" {
		_ = r.C.CloseSession(ctx, r.session)
		r.session = ""
	}
	if r.kernel != "" {
		_ = r.C.ShutdownKernel(ctx, r.kernel)
		r.kernel = ""
	}
	if r.nb != "" {
		_ = r.C.Delete(ctx, r.nb)
		r.nb = ""
	}
}

// define sends a py/ file once per kernel life.
func (r *Runtime) define(ctx context.Context, file string) error {
	if r.defined[file] {
		return nil
	}
	res, err := r.C.Execute(ctx, r.kernel, pySource(file), ExecuteOptions{Silent: true}, 2*time.Minute, interruptGrace)
	if err != nil {
		return err
	}
	if !res.OK {
		return fmt.Errorf("defining %s in the kernel failed: %s", file, res.Error)
	}
	r.defined[file] = true
	return nil
}

// wrapCall builds the cell that calls function(args...), keeps the answer in
// _ca_last and never lets an exception (with the cell's source line, which may
// hold a credential) reach the iopub stream.
func wrapCall(function string, args ...string) string {
	lits := make([]string, len(args))
	for i, a := range args {
		lits[i] = pyStr(a)
	}
	return "try:\n    _ca_last = " + function + "(" + strings.Join(lits, ", ") + ")\n" +
		"except BaseException as _ca_e:\n    _ca_last = {'ok': False, 'ename': type(_ca_e).__name__, 'error': 'call failed: ' + type(_ca_e).__name__}\n" +
		"try:\n    from IPython.display import JSON as _CaJSON\n    import json as _ca_j\n" +
		"    _ca_reply_obj = _CaJSON(_ca_j.loads(_ca_j.dumps(_ca_last, default=str)))\nexcept BaseException:\n    _ca_reply_obj = None\n"
}

// CallJSON calls a kernel function silently and returns its JSON answer.
func (r *Runtime) CallJSON(ctx context.Context, timeout time.Duration, function string, args ...string) (map[string]any, *Result, error) {
	res, err := r.C.Execute(ctx, r.kernel, wrapCall(function, args...),
		ExecuteOptions{Silent: true, UserExpressions: map[string]string{"r": "_ca_reply_obj"}}, timeout, interruptGrace)
	if err != nil {
		return nil, nil, err
	}
	if res.Unresponsive {
		return nil, res, nil
	}
	raw, ok := res.UserExpressions["r"]["application/json"]
	if !ok {
		if msg := res.UserExprErrors["r"]; msg != "" {
			return nil, res, fmt.Errorf("no JSON answer: %s", msg)
		}
		return nil, res, fmt.Errorf("no JSON answer (ok=%v err=%q)", res.OK, res.Error)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, res, err
	}
	return out, res, nil
}

// Provision installs the release into <Root>/<Tag> from inside the kernel (cached).
func (r *Runtime) Provision(ctx context.Context) (map[string]any, error) {
	t0 := time.Now()
	if err := r.define(ctx, "provision.py"); err != nil {
		return nil, err
	}
	out, _, err := r.CallJSON(ctx, 20*time.Minute, "_ca_provision", r.Root, r.Tag, PipVersion(r.Tag))
	if err != nil {
		return nil, err
	}
	if ok, _ := out["ok"].(bool); !ok {
		return out, fmt.Errorf("provisioning %s failed: %v", r.Tag, out["error"])
	}
	key := "provision cold"
	if cached, _ := out["cached"].(bool); cached {
		key = "provision warm"
	}
	r.T[key] = time.Since(t0)
	return out, nil
}

// Prepare defines the runner, imports chemotion_api from the release folder and
// logs in (once per kernel life). Credentials travel only in a silent request.
func (r *Runtime) Prepare(ctx context.Context) error {
	if r.ready {
		return nil
	}
	if err := r.define(ctx, "preamble.py"); err != nil {
		return err
	}
	t0 := time.Now()
	info, _, err := r.CallJSON(ctx, 2*time.Minute, "_ca_setup", r.ReleaseDir())
	if err != nil {
		return err
	}
	if ok, _ := info["ok"].(bool); !ok {
		return fmt.Errorf("setup: %v", info["error"])
	}
	r.Info = info
	r.T["import"] = time.Since(t0)
	if r.ELN.URL == "" {
		r.ready = true // import-only (no server for that line)
		return nil
	}
	t0 = time.Now()
	login, _, err := r.CallJSON(ctx, 2*time.Minute, "_ca_login", r.ELN.payload())
	if err != nil {
		return err
	}
	if ok, _ := login["ok"].(bool); !ok {
		return fmt.Errorf("%v", login["error"])
	}
	r.Info["login"] = login["how"]
	r.T["login"] = time.Since(t0)
	r.ready = true
	return nil
}

// RunResult is chemotion_runner.py's answer plus what the transport adds.
type RunResult struct {
	OK          bool            `json:"ok"`
	Stdout      string          `json:"stdout"`
	Result      json.RawMessage `json:"result"`
	Error       string          `json:"error"`
	Interrupted string          `json:"-"`
	Restarted   bool            `json:"-"`
}

// Run executes a snippet in the logged-in namespace. After `timeout` it is
// interrupted (KeyboardInterrupt lands in Error); a kernel that ignores the
// interrupt is restarted, and the next Run logs in again.
func (r *Runtime) Run(ctx context.Context, code string, timeout time.Duration) (*RunResult, error) {
	if err := r.Prepare(ctx); err != nil {
		return nil, err
	}
	arg := base64.StdEncoding.EncodeToString([]byte(code))
	for attempt := 0; ; attempt++ {
		out, res, err := r.callRun(ctx, timeout, arg)
		if err != nil {
			return nil, err
		}
		if res != nil && res.Unresponsive {
			rr := &RunResult{Error: res.Error, Interrupted: res.Interrupted, Restarted: true}
			if err := r.restart(ctx); err != nil {
				rr.Error += "\nRestart failed: " + err.Error()
				return rr, nil
			}
			rr.Error += "\nThe kernel ignored the interrupt and was restarted."
			return rr, nil
		}
		if en, _ := out["ename"].(string); en == "NameError" && attempt == 0 { // kernel restarted behind our back
			r.ready, r.defined = false, map[string]bool{}
			if err := r.Prepare(ctx); err != nil {
				return nil, err
			}
			continue
		}
		b, _ := json.Marshal(out)
		var rr RunResult
		_ = json.Unmarshal(b, &rr)
		if res != nil {
			rr.Interrupted = res.Interrupted
			if res.Interrupted != "" && rr.Error == "" {
				rr.Error = res.Interrupted
			}
		}
		return &rr, nil
	}
}

func (r *Runtime) callRun(ctx context.Context, timeout time.Duration, arg string) (map[string]any, *Result, error) {
	res, err := r.C.Execute(ctx, r.kernel, wrapCall("_ca_run", arg),
		ExecuteOptions{Silent: true, UserExpressions: map[string]string{"r": "_ca_reply_obj"}}, timeout, interruptGrace)
	if err != nil {
		return nil, nil, err
	}
	if res.Unresponsive {
		return nil, res, nil
	}
	raw, ok := res.UserExpressions["r"]["application/json"]
	if !ok {
		return nil, res, fmt.Errorf("no JSON answer (ok=%v err=%q)", res.OK, res.Error)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, res, err
	}
	return out, res, nil
}

func (r *Runtime) restart(ctx context.Context) error {
	t0 := time.Now()
	if err := r.C.RestartKernel(ctx, r.kernel); err != nil {
		return err
	}
	r.ready, r.defined = false, map[string]bool{}
	err := r.C.WaitReady(ctx, r.kernel, restartWaitTime)
	r.T["restart"] = time.Since(t0)
	return err
}

// ReadOnly runs agent.looks_read_only inside the kernel.
func (r *Runtime) ReadOnly(ctx context.Context, code string) (bool, string, error) {
	if err := r.define(ctx, "readonly.py"); err != nil {
		return false, "", err
	}
	out, _, err := r.CallJSON(ctx, time.Minute, "_ca_readonly", base64.StdEncoding.EncodeToString([]byte(code)))
	if err != nil {
		return false, "", err
	}
	ok, _ := out["ok"].(bool)
	reason, _ := out["reason"].(string)
	return ok, reason, nil
}

// Repo is where the chemotionapi release tarballs come from.
const repoTarball = "https://github.com/Chemotion/chemotionapi/archive/refs/tags/%s.tar.gz"

// FetchDocs downloads the release tarball over HTTPS and returns a tar.gz that
// holds only its docs/ folder (a few hundred KB instead of the whole repo).
func FetchDocs(ctx context.Context, tag string) ([]byte, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf(repoTarball, tag), nil)
	resp, err := (&http.Client{Timeout: 3 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub answered HTTP %d for %s", resp.StatusCode, tag)
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return nil, err
	}
	in := tar.NewReader(gz)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	out := tar.NewWriter(zw)
	for {
		h, err := in.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		// "chemotionapi-402.0.0/docs/x.rst" -> "docs/x.rst"
		i := strings.Index(h.Name, "/")
		if i < 0 || h.Typeflag != tar.TypeReg {
			continue
		}
		rel := h.Name[i+1:]
		if !strings.HasPrefix(rel, "docs/") || strings.Contains(rel, "..") {
			continue
		}
		h.Name = rel
		if err := out.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := io.Copy(out, in); err != nil {
			return nil, err
		}
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// APIReference builds CHEMOTION_API.md for this release: the docs come from Go
// (uploaded once, so a server without GitHub access works), the docstrings from
// the installed package in the kernel. Returns the Markdown.
func (r *Runtime) APIReference(ctx context.Context) (string, error) {
	t0 := time.Now()
	docs, err := FetchDocs(ctx, r.Tag)
	if err != nil {
		return "", err
	}
	r.T["apiref fetch docs"] = time.Since(t0)
	tarName := "apiref-docs.tar.gz"
	if err := r.C.Upload(ctx, path.Join(r.Folder, tarName), docs); err != nil {
		return "", err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = r.C.Delete(dctx, path.Join(r.Folder, tarName))
		_ = r.C.Delete(dctx, path.Join(r.Folder, "CHEMOTION_API.md"))
	}()
	if err := r.Prepare(ctx); err != nil {
		return "", err
	}
	if err := r.define(ctx, "apiref.py"); err != nil {
		return "", err
	}
	t1 := time.Now()
	// the kernel's cwd is the notebook's folder: the upload is right there
	extract := "import tarfile, tempfile, pathlib\n" +
		"_ca_tmp = tempfile.mkdtemp(prefix='ca-apiref-')\n" +
		"tarfile.open(" + pyStr(tarName) + ").extractall(_ca_tmp, filter='data')\n"
	res, err := r.C.Execute(ctx, r.kernel, extract, ExecuteOptions{Silent: true}, time.Minute, interruptGrace)
	if err != nil || !res.OK {
		return "", fmt.Errorf("extracting the docs in the kernel failed: %v %v", err, resErr(res))
	}
	out, _, err := r.CallJSON(ctx, 5*time.Minute, "_ca_apiref_here", r.Tag)
	if err != nil {
		return "", err
	}
	if ok, _ := out["ok"].(bool); !ok {
		return "", fmt.Errorf("apiref: %v", out["error"])
	}
	md, err := r.C.Download(ctx, path.Join(r.Folder, "CHEMOTION_API.md"))
	if err != nil {
		return "", err
	}
	r.T["apiref build+download"] = time.Since(t1)
	return string(md), nil
}

func resErr(r *Result) string {
	if r == nil {
		return ""
	}
	return r.Error
}

var _ = os.Getenv
