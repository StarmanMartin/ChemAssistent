// Package jupyter is the JupyterLab side of a conversation (port of jupyter.py; no GUI).
//
// Every conversation gets the folder <jupyter_folder>/<conversation id> on the Jupyter server with the
// notebook analysis.ipynb. Its kernel runs the agent's execute_jupyter code (started as the
// notebook's session, so it works in that folder and the user can open the notebook in JupyterLab
// and continue by hand); every snippet is appended there as a cell with its outputs.
//
// The folder is also the Jupyter end of the conversation's exchange folder (history.ExchangeDir on
// this computer, `exchange` in the snippets of both sides): Bridge.Run uploads what is new there
// before the code runs and downloads what is new in Jupyter afterwards. Chemotion credentials never
// reach the Jupyter server through this package.
//
// Background jobs (jobs package) run in a kernel of their own, started for the notebook
// jobs/<job id>.ipynb in that folder: job_runner.py runs the code inside the kernel and writes the
// job's state to jobs/<job id>.json and its printed output to jobs/<job id>.log, so nobody has to
// listen to the kernel while it works (hours or days); the watcher polls the state file.
//
// Only the standard Jupyter Server REST API (contents, sessions, kernels) and the kernel websocket
// (messaging protocol 5) are used, so JupyterLab, Notebook 7 and JupyterHub user servers
// (/user/<name>/) all work.
//
// Go never starts Python: the .py files in py/ are sent to the kernel as code.
package jupyter

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
)

const (
	// RequestTimeout bounds every single request to the server.
	RequestTimeout = 60 * time.Second
	// InterruptGrace is how long a kernel gets to report idle after an interrupt.
	InterruptGrace = 15 * time.Second
	// KernelName is the kernel spec every session uses.
	KernelName = "python3"
	// DefaultRestartWait is how long Restart waits for the kernel to answer again.
	DefaultRestartWait = 60 * time.Second

	wsReadLimit = 256 << 20
)

// JupyterError is a problem with JupyterLab (the type the job watcher records as the job's problem).
type JupyterError = jobs.JupyterError

func jerr(format string, args ...any) error {
	return &JupyterError{Message: fmt.Sprintf(format, args...)}
}

// Options say how to reach one Jupyter server.
type Options struct {
	// URL is the server's URL; a token in its query ("/lab?token=...") is used when Token is empty.
	URL      string
	Token    string
	Password string
	// VerifyTLS false accepts any certificate.
	VerifyTLS bool
}

// OptionsFrom reads the Jupyter fields of the settings.
func OptionsFrom(cfg config.Config) Options {
	return Options{URL: cfg.JupyterURL, Token: cfg.JupyterToken, Password: cfg.JupyterPassword, VerifyTLS: cfg.JupyterVerifyTLS}
}

// Client does REST and websocket access to one Jupyter server. It is safe for concurrent use.
type Client struct {
	base     string
	token    string
	password string
	verify   bool
	http     *http.Client
	// RestartWait is how long Restart waits for the kernel (default DefaultRestartWait).
	RestartWait time.Duration

	mu       sync.Mutex
	loggedIn bool
}

// NewClient prepares the client; nothing is sent yet.
func NewClient(o Options) *Client {
	base, urlToken := SplitURL(o.URL)
	token := o.Token
	if token == "" {
		token = urlToken
	}
	jar, _ := cookiejar.New(nil)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !o.VerifyTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user switched the check off
	}
	return &Client{
		base: base, token: token, password: o.Password, verify: o.VerifyTLS, RestartWait: DefaultRestartWait,
		http: &http.Client{Jar: jar, Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

// Base is the server's base URL without trailing slash (the job registry's "server").
func (c *Client) Base() string { return c.base }

func (c *Client) endpoint(path string) string { return c.base + "/" + strings.TrimLeft(path, "/") }

func (c *Client) cookie(name string) string {
	// Jupyter sets its cookies with path = base_url ("/user/x/"); the base without its trailing
	// slash would not match that path.
	u, err := url.Parse(c.base + "/")
	if err != nil {
		return ""
	}
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

// authorize adds the token or, after a password login, the _xsrf header.
func (c *Client) authorize(h http.Header) {
	if c.token != "" {
		h.Set("Authorization", "token "+c.token)
	}
	if x := c.cookie("_xsrf"); x != "" && c.token == "" {
		h.Set("X-XSRFToken", x)
	}
}

func bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, RequestTimeout)
}

// Login does the password login (a token needs none): the login form sets the session cookie;
// later requests send the _xsrf cookie back as header.
func (c *Client) Login(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loggedIn || c.token != "" || c.password == "" {
		c.loggedIn = true
		return nil
	}
	ctx, cancel := bounded(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("login"), nil)
	if err != nil {
		return jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	form := url.Values{"password": {c.password}, "_xsrf": {c.cookie("_xsrf")}}
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("login"), strings.NewReader(form.Encode()))
	if err != nil {
		return jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.http.Do(req)
	if err != nil {
		return jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	location := resp.Header.Get("Location")
	if location == "" {
		location = "/login"
	}
	if resp.StatusCode >= 400 || strings.Contains(location, "login") {
		return jerr("Login to JupyterLab at %s failed: check the password in the settings.", c.base)
	}
	c.loggedIn = true
	return nil
}

// Request does one REST call and returns the JSON body (nil for 204/empty, and for 404 with ok404).
func (c *Client) Request(ctx context.Context, method, path string, body any, query url.Values, ok404 bool) (json.RawMessage, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = b
	}
	resp, data, err := c.send(ctx, method, path, payload, query)
	if err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) &&
		c.token == "" && c.password != "" {
		// The password session may have expired (or the server restarted): log in again, once.
		c.mu.Lock()
		c.loggedIn = false
		c.mu.Unlock()
		resp, data, err = c.send(ctx, method, path, payload, query)
	}
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusNotFound && ok404:
		return nil, nil
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, jerr("JupyterLab at %s refused the request (HTTP %d): check the token or password in the settings.", c.base, resp.StatusCode)
	case resp.StatusCode >= 400:
		var e struct {
			Message string `json:"message"`
		}
		detail := ""
		if json.Unmarshal(data, &e) == nil {
			detail = e.Message
		}
		if detail == "" {
			detail = string(data)
		}
		return nil, jerr("%s %s: HTTP %d: %s", method, path, resp.StatusCode, firstRunes(detail, 500))
	case resp.StatusCode == http.StatusNoContent || len(data) == 0:
		return nil, nil
	}
	if !json.Valid(data) {
		return nil, jerr("%s did not return JSON; is this a Jupyter server?", c.endpoint(path))
	}
	return json.RawMessage(data), nil
}

// send logs in if needed and does one HTTP request; the body is read completely.
func (c *Client) send(ctx context.Context, method, path string, payload []byte, query url.Values) (*http.Response, []byte, error) {
	if err := c.Login(ctx); err != nil {
		return nil, nil, err
	}
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	ctx, cancel := bounded(ctx)
	defer cancel()
	target := c.endpoint(path)
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return nil, nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.authorize(req.Header)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, jerr("Cannot reach JupyterLab at %s: %v", c.base, err)
	}
	return resp, data, nil
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Test describes the server, or fails with a JupyterError (the settings' "Test JupyterLab").
func (c *Client) Test(ctx context.Context) (string, error) {
	var status struct {
		Kernels int `json:"kernels"`
	}
	raw, err := c.Request(ctx, "GET", "api/status", nil, nil, false)
	if err != nil {
		return "", err
	}
	_ = json.Unmarshal(raw, &status)
	raw, err = c.Request(ctx, "GET", "api/kernelspecs", nil, nil, false)
	if err != nil {
		return "", err
	}
	var specs struct {
		Kernelspecs map[string]json.RawMessage `json:"kernelspecs"`
	}
	_ = json.Unmarshal(raw, &specs)
	names := make([]string, 0, len(specs.Kernelspecs))
	for name := range specs.Kernelspecs {
		names = append(names, name)
	}
	sort.Strings(names)
	if _, ok := specs.Kernelspecs[KernelName]; !ok {
		return "", jerr("Connected, but the server has no %s kernel (only: %s).", KernelName, strings.Join(names, ", "))
	}
	raw, err = c.Request(ctx, "GET", "api", nil, nil, false)
	if err != nil {
		return "", err
	}
	var about struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(raw, &about)
	if about.Version == "" {
		about.Version = "?"
	}
	return fmt.Sprintf("Connected to Jupyter Server %s; kernels: %s; %d running.", about.Version, strings.Join(names, ", "), status.Kernels), nil
}

// --- contents -------------------------------------------------------------------

// Model is a contents model (a file or directory entry).
type Model struct {
	Name         string          `json:"name"`
	Path         string          `json:"path"`
	Type         string          `json:"type"`
	Format       string          `json:"format"`
	LastModified string          `json:"last_modified"`
	Size         int64           `json:"size"`
	Content      json.RawMessage `json:"content"`
}

// Get reads the contents model of path (with its content when content is set; format "base64" or
// "text" asks for a file in that format). Nil when it does not exist.
func (c *Client) Get(ctx context.Context, path string, content bool, format string) (*Model, error) {
	q := url.Values{"content": {"0"}}
	if content {
		q.Set("content", "1")
	}
	if format != "" {
		q.Set("format", format)
		q.Set("type", "file")
	}
	raw, err := c.Request(ctx, "GET", "api/contents/"+quotePath(path), nil, q, true)
	if err != nil || raw == nil {
		return nil, err
	}
	var m Model
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, jerr("%s did not return a contents model; is this a Jupyter server?", c.endpoint(path))
	}
	return &m, nil
}

// EnsureDir makes every level of path (mkdir -p).
func (c *Client) EnsureDir(ctx context.Context, path string) error {
	current := ""
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if current != "" {
			current += "/"
		}
		current += part
		m, err := c.Get(ctx, current, false, "")
		if err != nil {
			return err
		}
		if m == nil {
			if _, err := c.Request(ctx, "PUT", "api/contents/"+quotePath(current), map[string]any{"type": "directory"}, nil, false); err != nil {
				return err
			}
		}
	}
	return nil
}

// Files lists every file below path: relative slash path -> contents model (no content), without
// dotfiles and checkpoints.
func (c *Client) Files(ctx context.Context, path string) (map[string]Model, error) {
	result := map[string]Model{}
	root := strings.Trim(path, "/")
	pending := []string{root}
	for len(pending) > 0 {
		folder := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		m, err := c.Get(ctx, folder, true, "")
		if err != nil {
			return nil, err
		}
		if m == nil || m.Type != "directory" {
			continue
		}
		var items []Model
		if err := json.Unmarshal(m.Content, &items); err != nil {
			continue
		}
		for _, item := range items {
			if item.Name == "" || strings.HasPrefix(item.Name, ".") {
				continue
			}
			if item.Type == "directory" {
				pending = append(pending, item.Path)
			} else {
				rel := item.Path
				if len(rel) > len(root)+1 {
					rel = rel[len(root)+1:]
				}
				result[rel] = item
			}
		}
	}
	return result, nil
}

// Upload writes a file (base64) and returns its model.
func (c *Client) Upload(ctx context.Context, remote string, data []byte) (Model, error) {
	raw, err := c.Request(ctx, "PUT", "api/contents/"+quotePath(remote), map[string]any{
		"type": "file", "format": "base64", "content": base64.StdEncoding.EncodeToString(data)}, nil, false)
	var m Model
	if err == nil && raw != nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m, err
}

// Download reads a file.
func (c *Client) Download(ctx context.Context, remote string) ([]byte, error) {
	m, err := c.Get(ctx, remote, true, "base64")
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, jerr("%s is gone from JupyterLab.", remote)
	}
	var content string
	_ = json.Unmarshal(m.Content, &content)
	if m.Format == "base64" {
		return base64.StdEncoding.DecodeString(content)
	}
	return []byte(content), nil
}

// ReadText reads a text file (nil, false when it does not exist).
func (c *Client) ReadText(ctx context.Context, remote string) (string, bool, error) {
	m, err := c.Get(ctx, remote, true, "text")
	if err != nil || m == nil {
		return "", false, err
	}
	var content string
	_ = json.Unmarshal(m.Content, &content)
	return content, true, nil
}

// Delete removes a file or folder (a missing one is fine).
func (c *Client) Delete(ctx context.Context, remote string) error {
	_, err := c.Request(ctx, "DELETE", "api/contents/"+quotePath(remote), nil, nil, true)
	return err
}

// ReadNotebook returns the notebook's JSON content (nil if there is none).
func (c *Client) ReadNotebook(ctx context.Context, path string) (json.RawMessage, error) {
	m, err := c.Get(ctx, path, true, "")
	if err != nil || m == nil {
		return nil, err
	}
	return m.Content, nil
}

// WriteNotebook saves a notebook (any value that marshals to nbformat JSON).
func (c *Client) WriteNotebook(ctx context.Context, path string, notebook any) error {
	_, err := c.Request(ctx, "PUT", "api/contents/"+quotePath(path),
		map[string]any{"type": "notebook", "format": "json", "content": notebook}, nil, false)
	return err
}

// --- sessions and kernels ----------------------------------------------------------

// Session returns the kernel id of the notebook's session; Jupyter returns the existing session when
// the notebook is already open (the same live kernel).
func (c *Client) Session(ctx context.Context, path string) (string, error) {
	name := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		name = path[i+1:]
	}
	raw, err := c.Request(ctx, "POST", "api/sessions", map[string]any{
		"path": path, "name": name, "type": "notebook", "kernel": map[string]any{"name": KernelName}}, nil, false)
	if err != nil {
		return "", err
	}
	var m struct {
		Kernel struct {
			ID string `json:"id"`
		} `json:"kernel"`
	}
	_ = json.Unmarshal(raw, &m)
	if m.Kernel.ID == "" {
		return "", jerr("JupyterLab did not start a kernel.")
	}
	return m.Kernel.ID, nil
}

// CloseSession shuts down the session (and kernel) of the notebook at path, if any.
func (c *Client) CloseSession(ctx context.Context, path string) error {
	raw, err := c.Request(ctx, "GET", "api/sessions", nil, nil, false)
	if err != nil {
		return err
	}
	var sessions []struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	_ = json.Unmarshal(raw, &sessions)
	for _, s := range sessions {
		if strings.Trim(s.Path, "/") == strings.Trim(path, "/") {
			if _, err := c.Request(ctx, "DELETE", "api/sessions/"+s.ID, nil, nil, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// Interrupt sends SIGINT (or the platform's equivalent) to the kernel.
func (c *Client) Interrupt(ctx context.Context, kernelID string) error {
	_, err := c.Request(ctx, "POST", "api/kernels/"+kernelID+"/interrupt", nil, nil, false)
	return err
}

// Restart restarts the kernel and waits (RestartWait) until it answers again.
func (c *Client) Restart(ctx context.Context, kernelID string) error {
	if _, err := c.Request(ctx, "POST", "api/kernels/"+kernelID+"/restart", nil, nil, false); err != nil {
		return err
	}
	return c.WaitReady(ctx, kernelID, c.RestartWait)
}

// Shutdown shuts the kernel down (a missing one is fine).
func (c *Client) Shutdown(ctx context.Context, kernelID string) error {
	_, err := c.Request(ctx, "DELETE", "api/kernels/"+kernelID, nil, nil, true)
	return err
}

// KernelState is the kernel's execution_state (idle, busy, ...); exists is false if it is gone.
func (c *Client) KernelState(ctx context.Context, kernelID string) (state string, exists bool, err error) {
	raw, err := c.Request(ctx, "GET", "api/kernels/"+kernelID, nil, nil, true)
	if err != nil || raw == nil {
		return "", false, err
	}
	var m struct {
		State string `json:"execution_state"`
	}
	_ = json.Unmarshal(raw, &m)
	if m.State == "" {
		m.State = "unknown"
	}
	return m.State, true, nil
}

// --- the kernel channels websocket --------------------------------------------------

func (c *Client) dialKernel(ctx context.Context, kernelID, session string) (*websocket.Conn, error) {
	if err := c.Login(ctx); err != nil {
		return nil, err
	}
	u, err := url.Parse(c.base)
	if err != nil {
		return nil, err
	}
	scheme := "ws"
	if u.Scheme == "https" {
		scheme = "wss"
	}
	target := fmt.Sprintf("%s://%s%s/api/kernels/%s/channels?session_id=%s", scheme, u.Host, u.Path, kernelID, session)
	h := http.Header{}
	c.authorize(h)
	dctx, cancel := bounded(ctx)
	defer cancel()
	conn, _, err := websocket.Dial(dctx, target, &websocket.DialOptions{HTTPHeader: h, HTTPClient: c.http})
	if err != nil {
		return nil, jerr("Cannot connect to the kernel at %s: %v", c.base, err)
	}
	conn.SetReadLimit(wsReadLimit)
	return conn, nil
}

type frame struct {
	data []byte
	err  error
}

// pump reads frames in a goroutine (a cancelled Read context closes the connection, so the caller
// selects on the channel instead).
func pump(ctx context.Context, conn *websocket.Conn) <-chan frame {
	ch := make(chan frame, 64)
	go func() {
		defer close(ch)
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				select {
				case ch <- frame{err: err}:
				case <-ctx.Done():
				}
				return
			}
			if typ != websocket.MessageText { // binary frames: not requested
				continue
			}
			select {
			case ch <- frame{data: data}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

// request opens a websocket to the kernel and sends one shell request.
func (c *Client) request(ctx context.Context, kernelID, msgType string, content any) (*websocket.Conn, <-chan frame, string, context.CancelFunc, error) {
	session := randomID()
	conn, err := c.dialKernel(ctx, kernelID, session)
	if err != nil {
		return nil, nil, "", nil, err
	}
	msg, msgID, err := newRequest(session, msgType, content)
	if err != nil {
		conn.CloseNow()
		return nil, nil, "", nil, err
	}
	wctx, wcancel := bounded(ctx)
	err = conn.Write(wctx, websocket.MessageText, msg)
	wcancel()
	if err != nil {
		conn.CloseNow()
		return nil, nil, "", nil, jerr("Cannot send code to the kernel at %s: %v", c.base, err)
	}
	rctx, stop := context.WithCancel(context.Background())
	frames := pump(rctx, conn)
	return conn, frames, msgID, func() { stop(); conn.CloseNow() }, nil
}

// Answers is true if the kernel answers a kernel_info_request within timeout: it is not busy running
// code (a kernel handles shell requests one at a time). Jupyter Server may report a kernel it
// restarted after a crash as "busy" for minutes; this asks the kernel itself.
func (c *Client) Answers(ctx context.Context, kernelID string, timeout time.Duration) (bool, error) {
	_, frames, msgID, closeAll, err := c.request(ctx, kernelID, "kernel_info_request", map[string]any{})
	if err != nil {
		return false, err
	}
	defer closeAll()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-frames:
			if !ok || f.err != nil {
				return false, jerr("The connection to the kernel broke: %v", errOr(f.err))
			}
			var m Message
			if json.Unmarshal(f.data, &m) != nil {
				continue
			}
			if parentID(&m) == msgID && m.Header.MsgType == "kernel_info_reply" {
				return true, nil
			}
		case <-timer.C:
			return false, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func errOr(err error) error {
	if err == nil {
		return errors.New("closed")
	}
	return err
}

// WaitReady blocks until the kernel answers a kernel_info_request (after a start or restart).
func (c *Client) WaitReady(ctx context.Context, kernelID string, within time.Duration) error {
	deadline := time.Now().Add(within)
	var last error
	for time.Now().Before(deadline) {
		ok, err := c.Answers(ctx, kernelID, 3*time.Second)
		if ok {
			return nil
		}
		if err != nil {
			last = err
			if ctx.Err() != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if last == nil {
		last = errors.New("no answer")
	}
	return jerr("The kernel did not become ready: %v", last)
}

// Start sends code to the kernel and returns once it started running; the kernel keeps going after
// the websocket closes (background jobs).
func (c *Client) Start(ctx context.Context, kernelID, code string) error {
	_, frames, msgID, closeAll, err := c.request(ctx, kernelID, "execute_request",
		executeContent(code, ExecuteOptions{}))
	if err != nil {
		return err
	}
	defer closeAll()
	timer := time.NewTimer(RequestTimeout)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-frames:
			if !ok || f.err != nil {
				return jerr("The connection to the kernel broke: %v", errOr(f.err))
			}
			var m Message
			if json.Unmarshal(f.data, &m) != nil || parentID(&m) != msgID {
				continue
			}
			var content struct {
				State string `json:"execution_state"`
			}
			_ = json.Unmarshal(m.Content, &content)
			switch m.Header.MsgType {
			case "status":
				if content.State == "busy" {
					return nil
				}
			case "execute_reply", "error":
				return nil // already over: the state file says how it went
			}
		case <-timer.C:
			return jerr("The job's kernel did not start running the code.")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Execute runs code in the kernel and collects what it outputs. After opt.Timeout, or when ctx is
// cancelled (a user's stop), the kernel is interrupted; if it does not report idle within opt.Grace
// the outcome has Unresponsive set and the caller restarts the kernel. Problems with the server
// are errors; a broken connection during the run is an Outcome with OK false.
func (c *Client) Execute(ctx context.Context, kernelID, code string, opt ExecuteOptions) (*Outcome, error) {
	if opt.Grace <= 0 {
		opt.Grace = InterruptGrace
	}
	// The cancellation of ctx means "stop the code", not "drop the connection": the stop is done
	// by the loop below, so everything else runs on a context that survives it.
	_, frames, msgID, closeAll, err := c.request(context.WithoutCancel(ctx), kernelID, "execute_request", executeContent(code, opt))
	if err != nil {
		return nil, err
	}
	defer closeAll()
	col := NewCollector(msgID)
	var timeout <-chan time.Time
	timer := time.NewTimer(time.Hour)
	if opt.Timeout > 0 {
		timer.Reset(opt.Timeout)
		timeout = timer.C
	} else {
		timer.Stop()
	}
	defer timer.Stop()
	interrupted := ""
	interrupt := func(reason string) {
		interrupted = reason
		ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = c.Interrupt(ictx, kernelID)
		cancel()
		timer.Reset(opt.Grace)
		timeout = timer.C
	}
	done := ctx.Done()
	for !col.Done() {
		select {
		case f, ok := <-frames:
			var broken error
			if !ok || f.err != nil {
				broken = errOr(f.err)
			} else if err := col.Feed(f.data); err != nil {
				broken = err
			}
			if broken != nil {
				col.res.OK = false
				col.res.Error = fmt.Sprintf("The connection to the kernel broke: %v", broken)
				return col.Finish(interrupted), nil
			}
		case <-timeout:
			if interrupted == "" {
				interrupt(fmt.Sprintf("Stopped after %.0f s (execution_timeout).", opt.Timeout.Seconds()))
				continue
			}
			res := col.Finish(interrupted)
			res.Unresponsive = true
			return res, nil
		case <-done:
			done = nil
			if interrupted == "" {
				interrupt("Cancelled by the user.")
			}
		}
	}
	return col.Finish(interrupted), nil
}
