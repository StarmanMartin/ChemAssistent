package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const (
	requestTimeout  = 60 * time.Second
	interruptGrace  = 15 * time.Second
	kernelName      = "python3"
	wsReadLimit     = 256 << 20
	restartWaitTime = 60 * time.Second
)

// Client talks to one Jupyter server: REST (token or password login),
// contents API, sessions, kernel channels websocket.
type Client struct {
	Base     string // http://host:port[/prefix], no trailing slash
	Token    string
	Password string
	http     *http.Client
	xsrf     string
	loggedIn bool
}

func NewClient(base, token, password string, insecureTLS bool) (*Client, error) {
	base, urlToken := SplitURL(base)
	if token == "" {
		token = urlToken
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &Client{Base: base, Token: token, Password: password,
		http: &http.Client{Jar: jar, Timeout: requestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}}
	_ = insecureTLS // the spike talks to localhost over plain http
	return c, nil
}

// SplitURL: base URL and token from a URL as Jupyter prints it
// (http://host:8888/lab?token=abc -> http://host:8888, abc).
func SplitURL(raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimRight(raw, "/"), ""
	}
	token := u.Query().Get("token")
	path := u.Path
	for _, suffix := range []string{"/lab", "/tree", "/notebooks", "/login"} {
		if i := strings.Index(path, suffix); i >= 0 && (len(path) == i+len(suffix) || path[i+len(suffix)] == '/') {
			path = path[:i]
			break
		}
	}
	u.Path, u.RawQuery, u.Fragment = strings.TrimRight(path, "/"), "", ""
	return u.String(), token
}

type JupyterError struct{ Msg string }

func (e *JupyterError) Error() string { return e.Msg }

func (c *Client) endpoint(path string) string { return c.Base + "/" + strings.TrimLeft(path, "/") }

func (c *Client) authorize(req *http.Request) {
	if c.Token != "" {
		req.Header.Set("Authorization", "token "+c.Token)
	}
	if c.xsrf != "" {
		req.Header.Set("X-XSRFToken", c.xsrf)
	}
}

func (c *Client) cookie(name string) string {
	u, _ := url.Parse(c.Base)
	for _, ck := range c.http.Jar.Cookies(u) {
		if ck.Name == name {
			return ck.Value
		}
	}
	return ""
}

// Login performs the password login (a token needs none): GET login for the
// _xsrf cookie, POST the form; later requests carry the cookie + X-XSRFToken.
func (c *Client) Login(ctx context.Context) error {
	if c.loggedIn || c.Token != "" || c.Password == "" {
		c.loggedIn = true
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", c.endpoint("login"), nil)
	resp, err := c.http.Do(req)
	if err != nil {
		return &JupyterError{"Cannot reach JupyterLab at " + c.Base + ": " + err.Error()}
	}
	resp.Body.Close()
	xsrf := c.cookie("_xsrf")
	form := url.Values{"password": {c.Password}, "_xsrf": {xsrf}}
	req, _ = http.NewRequestWithContext(ctx, "POST", c.endpoint("login"), strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = c.http.Do(req)
	if err != nil {
		return &JupyterError{"Cannot reach JupyterLab at " + c.Base + ": " + err.Error()}
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 || strings.Contains(resp.Header.Get("Location"), "login") {
		return &JupyterError{"Login to JupyterLab at " + c.Base + " failed: check the password."}
	}
	c.xsrf = c.cookie("_xsrf")
	c.loggedIn = true
	return nil
}

// Request does one REST call; the decoded JSON body (nil for 204/empty), ok404 turns 404 into nil.
func (c *Client) Request(ctx context.Context, method, path string, body any, ok404 bool) (map[string]any, []any, error) {
	if err := c.Login(ctx); err != nil {
		return nil, nil, err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path), rd)
	if err != nil {
		return nil, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.authorize(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, &JupyterError{"Cannot reach JupyterLab at " + c.Base + ": " + err.Error()}
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == 404 && ok404:
		return nil, nil, nil
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return nil, nil, &JupyterError{fmt.Sprintf("JupyterLab refused the request (HTTP %d): check the token or password.", resp.StatusCode)}
	case resp.StatusCode >= 400:
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &e)
		if e.Message == "" {
			e.Message = string(data)
		}
		if len(e.Message) > 500 {
			e.Message = e.Message[:500]
		}
		return nil, nil, &JupyterError{fmt.Sprintf("%s %s: HTTP %d: %s", method, path, resp.StatusCode, e.Message)}
	case resp.StatusCode == 204 || len(data) == 0:
		return nil, nil, nil
	}
	trim := bytes.TrimSpace(data)
	if len(trim) > 0 && trim[0] == '[' {
		var arr []any
		if err := json.Unmarshal(trim, &arr); err != nil {
			return nil, nil, &JupyterError{c.endpoint(path) + " did not return JSON; is this a Jupyter server?"}
		}
		return nil, arr, nil
	}
	var obj map[string]any
	if err := json.Unmarshal(trim, &obj); err != nil {
		return nil, nil, &JupyterError{c.endpoint(path) + " did not return JSON; is this a Jupyter server?"}
	}
	return obj, nil, nil
}

func quotePath(p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// Test describes the server (the settings' "Test JupyterLab").
func (c *Client) Test(ctx context.Context) (string, error) {
	_, _, err := c.Request(ctx, "GET", "api/status", nil, false)
	if err != nil {
		return "", err
	}
	specs, _, err := c.Request(ctx, "GET", "api/kernelspecs", nil, false)
	if err != nil {
		return "", err
	}
	ks, _ := specs["kernelspecs"].(map[string]any)
	if _, ok := ks[kernelName]; !ok {
		return "", &JupyterError{"the server has no " + kernelName + " kernel"}
	}
	info, _, _ := c.Request(ctx, "GET", "api", nil, false)
	return fmt.Sprintf("Jupyter Server %v", info["version"]), nil
}

// --- contents ---------------------------------------------------------------

func (c *Client) Get(ctx context.Context, path string, content bool) (map[string]any, error) {
	flag := 0
	if content {
		flag = 1
	}
	m, _, err := c.Request(ctx, "GET", fmt.Sprintf("api/contents/%s?content=%d", quotePath(path), flag), nil, true)
	return m, err
}

// EnsureDir makes every level of path (mkdir -p).
func (c *Client) EnsureDir(ctx context.Context, path string) error {
	cur := ""
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		if cur != "" {
			cur += "/"
		}
		cur += part
		if m, err := c.Get(ctx, cur, false); err != nil {
			return err
		} else if m == nil {
			if _, _, err := c.Request(ctx, "PUT", "api/contents/"+quotePath(cur), map[string]any{"type": "directory"}, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Client) Upload(ctx context.Context, remote string, data []byte) error {
	_, _, err := c.Request(ctx, "PUT", "api/contents/"+quotePath(remote), map[string]any{
		"type": "file", "format": "base64", "content": base64.StdEncoding.EncodeToString(data)}, false)
	return err
}

func (c *Client) Download(ctx context.Context, remote string) ([]byte, error) {
	m, _, err := c.Request(ctx, "GET", fmt.Sprintf("api/contents/%s?content=1&type=file&format=base64", quotePath(remote)), nil, true)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, &JupyterError{remote + " is gone from JupyterLab."}
	}
	s, _ := m["content"].(string)
	if f, _ := m["format"].(string); f == "base64" {
		return base64.StdEncoding.DecodeString(s)
	}
	return []byte(s), nil
}

func (c *Client) Delete(ctx context.Context, remote string) error {
	_, _, err := c.Request(ctx, "DELETE", "api/contents/"+quotePath(remote), nil, true)
	return err
}

// --- sessions and kernels -------------------------------------------------------

// Session returns the session id and kernel id of the notebook at path (the
// existing session when the notebook is already open: the same live kernel).
func (c *Client) Session(ctx context.Context, path string) (sessionID, kernelID string, err error) {
	name := path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		name = path[i+1:]
	}
	m, _, err := c.Request(ctx, "POST", "api/sessions", map[string]any{
		"path": path, "name": name, "type": "notebook", "kernel": map[string]any{"name": kernelName}}, false)
	if err != nil {
		return "", "", err
	}
	k, _ := m["kernel"].(map[string]any)
	kid, _ := k["id"].(string)
	sid, _ := m["id"].(string)
	if kid == "" {
		return "", "", &JupyterError{"JupyterLab did not start a kernel."}
	}
	return sid, kid, nil
}

// CloseSession shuts the session and its kernel down.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	_, _, err := c.Request(ctx, "DELETE", "api/sessions/"+sessionID, nil, true)
	return err
}

func (c *Client) Interrupt(ctx context.Context, kernelID string) error {
	_, _, err := c.Request(ctx, "POST", "api/kernels/"+kernelID+"/interrupt", nil, false)
	return err
}

func (c *Client) RestartKernel(ctx context.Context, kernelID string) error {
	_, _, err := c.Request(ctx, "POST", "api/kernels/"+kernelID+"/restart", nil, false)
	return err
}

func (c *Client) ShutdownKernel(ctx context.Context, kernelID string) error {
	_, _, err := c.Request(ctx, "DELETE", "api/kernels/"+kernelID, nil, true)
	return err
}

// KernelState is the server's execution_state ("" if the kernel is gone).
func (c *Client) KernelState(ctx context.Context, kernelID string) (string, error) {
	m, _, err := c.Request(ctx, "GET", "api/kernels/"+kernelID, nil, true)
	if err != nil || m == nil {
		return "", err
	}
	s, _ := m["execution_state"].(string)
	return s, nil
}

// --- the kernel channels websocket ---------------------------------------------------

func (c *Client) dialKernel(ctx context.Context, kernelID, session string) (*websocket.Conn, error) {
	if err := c.Login(ctx); err != nil {
		return nil, err
	}
	u, err := url.Parse(c.Base)
	if err != nil {
		return nil, err
	}
	scheme := "ws"
	if u.Scheme == "https" {
		scheme = "wss"
	}
	target := fmt.Sprintf("%s://%s%s/api/kernels/%s/channels?session_id=%s", scheme, u.Host, u.Path, kernelID, session)
	h := http.Header{}
	if c.Token != "" {
		h.Set("Authorization", "token "+c.Token)
	}
	if c.xsrf != "" {
		h.Set("X-XSRFToken", c.xsrf)
	}
	conn, _, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: h, HTTPClient: c.http})
	if err != nil {
		return nil, &JupyterError{"Cannot connect to the kernel at " + c.Base + ": " + err.Error()}
	}
	conn.SetReadLimit(wsReadLimit)
	return conn, nil
}

type frame struct {
	data []byte
	err  error
}

// pump reads frames in a goroutine (a cancelled Read context would close the
// connection, so the loop selects on the channel instead).
func pump(ctx context.Context, conn *websocket.Conn) <-chan frame {
	ch := make(chan frame, 64)
	go func() {
		defer close(ch)
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				ch <- frame{err: err}
				return
			}
			if typ == websocket.MessageText {
				ch <- frame{data: data}
			}
		}
	}()
	return ch
}

// Execute runs code in the kernel and collects its outputs. After `timeout`
// (or when ctx is cancelled) the kernel is interrupted; if it does not report
// idle within `grace`, the result has Unresponsive set (the caller restarts).
func (c *Client) Execute(ctx context.Context, kernelID, code string, opt ExecuteOptions, timeout, grace time.Duration) (*Result, error) {
	session := uuid.NewString()
	rctx, stop := context.WithCancel(context.Background())
	defer stop()
	conn, err := c.dialKernel(ctx, kernelID, session)
	if err != nil {
		return nil, err
	}
	defer conn.CloseNow()
	frames := pump(rctx, conn)
	msg, msgID, err := newRequest(session, "execute_request", executeContent(code, opt))
	if err != nil {
		return nil, err
	}
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return nil, &JupyterError{"Cannot send code to the kernel: " + err.Error()}
	}
	col := NewCollector(msgID)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	interrupted := ""
	done := ctx.Done()
	for !col.Done() {
		select {
		case f, ok := <-frames:
			if !ok || f.err != nil {
				res := col.Finish(interrupted)
				res.OK = false
				if res.Error == "" || interrupted != "" {
					res.Error += "\nThe connection to the kernel broke."
				}
				return res, nil
			}
			if err := col.Feed(f.data); err != nil {
				return nil, err
			}
		case <-timer.C:
			if interrupted == "" {
				interrupted = fmt.Sprintf("Stopped after %.0f s (execution_timeout).", timeout.Seconds())
				ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = c.Interrupt(ictx, kernelID)
				cancel()
				timer.Reset(grace)
			} else {
				res := col.Finish(interrupted)
				res.Unresponsive = true
				return res, nil
			}
		case <-done:
			if interrupted == "" {
				interrupted = "Cancelled by the user."
				ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				_ = c.Interrupt(ictx, kernelID)
				cancel()
				timer.Reset(grace)
				done = nil
			}
		}
	}
	return col.Finish(interrupted), nil
}

// WaitReady blocks until the kernel answers a kernel_info_request (after start or restart).
func (c *Client) WaitReady(ctx context.Context, kernelID string, within time.Duration) error {
	deadline := time.Now().Add(within)
	var last error
	for time.Now().Before(deadline) {
		if ok, err := c.answers(ctx, kernelID, 3*time.Second); ok {
			return nil
		} else if err != nil {
			last = err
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
	return &JupyterError{"the kernel did not become ready: " + last.Error()}
}

// answers is true if the kernel answers a kernel_info_request within timeout.
func (c *Client) answers(ctx context.Context, kernelID string, timeout time.Duration) (bool, error) {
	session := uuid.NewString()
	rctx, stop := context.WithCancel(context.Background())
	defer stop()
	conn, err := c.dialKernel(ctx, kernelID, session)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	frames := pump(rctx, conn)
	msg, msgID, _ := newRequest(session, "kernel_info_request", map[string]any{})
	if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
		return false, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case f, ok := <-frames:
			if !ok || f.err != nil {
				return false, errors.New("connection closed")
			}
			var m Message
			if json.Unmarshal(f.data, &m) != nil {
				continue
			}
			var p struct {
				MsgID string `json:"msg_id"`
			}
			_ = json.Unmarshal(m.ParentHeader, &p)
			if p.MsgID == msgID && m.Header.MsgType == "kernel_info_reply" {
				return true, nil
			}
		case <-timer.C:
			return false, nil
		}
	}
}
