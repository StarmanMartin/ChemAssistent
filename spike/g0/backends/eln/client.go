// Package eln is a read-only client of the Chemotion ELN REST API, ported from
// chemotion_api (connection.py, collection.py, elements/__init__.py) and the
// Explorer (explorer.py). Only GET requests are made, besides the login POST.
package eln

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Line is the ELN release line: collections and shared listings differ.
type Line int

const (
	LineUnknown Line = iota
	Line3            // ELN 3.x (chemotionapi v312): roots.json, syncCollections, sync_collection_id
	Line4            // ELN 4.x (chemotionapi v401/v402): /collections/ with own + shared_with_me
)

// TokenEnv names the environment variable holding an API token (as the Python
// Instance(url, token=...) path).
const TokenEnv = "CHEMASSISTENT_ELN_TOKEN"

// Error is a failed request; Status is 0 for transport errors.
type Error struct {
	Status  int
	Method  string
	URL     string
	Message string
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("%s [%s %s]", e.Message, e.Method, e.URL)
	}
	return fmt.Sprintf("%d -> %s [%s %s]", e.Status, e.Message, e.Method, e.URL)
}

// ErrLoginFailed is returned by Login for a refused password.
var ErrLoginFailed = errors.New("could not login")

// Client is bound to one ELN origin. The bearer token is only ever sent there.
type Client struct {
	base  string
	http  *http.Client
	token string
	// Line is detected from /about by DetectLine; zero means "not yet".
	Line Line
}

// New creates a client. verifyTLS=false disables certificate checks (config verify_tls).
func New(baseURL string, verifyTLS bool) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if !verifyTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // user's explicit choice
	}
	return &Client{
		base: strings.TrimRight(baseURL, "/"),
		// (connect 2 s, read 500 s) in Python; here one overall generous timeout.
		http: &http.Client{Transport: transport, Timeout: 120 * time.Second},
	}
}

func (c *Client) BaseURL() string { return c.base }

// SetToken is Instance.login_token: the token is not checked.
func (c *Client) SetToken(token string) { c.token = token }

func (c *Client) Token() string { return c.token }

// jwtExpiry reads the exp claim of a JWT without verifying it (nil for others).
func jwtExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	seg := parts[1]
	if m := len(seg) % 4; m != 0 {
		seg += strings.Repeat("=", 4-m)
	}
	raw, err := decodeURLBase64(seg)
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp *float64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp == nil {
		return time.Time{}, false
	}
	return time.Unix(int64(*claims.Exp), 0), true
}

// get performs one GET with the session headers; query values go into the URL.
func (c *Client) get(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	if c.token != "" && !strings.HasPrefix(path, "/api/v1/public/") && strings.TrimRight(path, "/") != "/about" {
		if exp, ok := jwtExpiry(c.token); ok && !exp.After(time.Now()) {
			return nil, fmt.Errorf("the login token expired at %s: log in again", exp.UTC().Format("2006-01-02 15:04 UTC"))
		}
	}
	target := c.base + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	// Reads are idempotent: retry transport failures like the Python client (3 tries, 1 s, 2 s).
	var last error
	for attempt := 0; attempt < 3; attempt++ {
		resp, err := c.http.Do(req)
		if err == nil {
			return resp, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Duration(attempt+1) * time.Second):
		}
	}
	return nil, &Error{Method: "GET", URL: target, Message: "could not reach the server: " + last.Error()}
}

var titleRe = regexp.MustCompile(`(?is)<title>(.*?)</title>`)

func snippet(body []byte) string {
	text := string(body)
	head := text
	if len(head) > 200 {
		head = head[:200]
	}
	if strings.Contains(strings.ToLower(head), "<html") {
		if m := titleRe.FindStringSubmatch(text); m != nil {
			return strings.TrimSpace(m[1])
		}
		return "HTML error page"
	}
	if len(text) > 500 {
		return text[:500] + "..."
	}
	return text
}

func statusError(resp *http.Response, body []byte) *Error {
	return &Error{Status: resp.StatusCode, Method: resp.Request.Method, URL: resp.Request.URL.String(), Message: snippet(body)}
}

// getJSON decodes a 200 JSON answer into out; headers are returned.
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, out any) (http.Header, error) {
	resp, err := c.get(ctx, path, query)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(resp, body)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, fmt.Errorf("%s: not JSON: %w", path, err)
		}
	}
	return resp.Header, nil
}

// Ping is /api/v1/public/ping (204).
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.get(ctx, "/api/v1/public/ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("could not ping the Chemotion instance: %s", c.base)
	}
	return nil
}

var versionRe = regexp.MustCompile(`Version:\s*v?(\d+(?:\.\d+)*)`)

// ServerVersion reads the ELN version from the public /about page ("4.0.2").
func (c *Client) ServerVersion(ctx context.Context) (string, error) {
	resp, err := c.get(ctx, "/about", nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 500_000))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("/about answered HTTP %d", resp.StatusCode)
	}
	m := versionRe.FindSubmatch(body)
	if m == nil {
		return "", errors.New("/about names no version")
	}
	return string(m[1]), nil
}

// DetectLine sets c.Line from the server version (major 3 -> Line3, else Line4).
func (c *Client) DetectLine(ctx context.Context) (Line, string, error) {
	version, err := c.ServerVersion(ctx)
	if err != nil {
		return LineUnknown, "", err
	}
	major, _ := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	if major <= 3 {
		c.Line = Line3
	} else {
		c.Line = Line4
	}
	return c.Line, version, nil
}

// Login is Instance.login: POST /api/v1/public/token with a form body, 201 and {"token"}.
// This is the only non-GET request of the package.
func (c *Client) Login(ctx context.Context, user, password string) error {
	form := url.Values{"username": {user}, "password": {password}}
	target := c.base + "/api/v1/public/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return &Error{Method: "POST", URL: target, Message: "could not reach the server: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated {
		return ErrLoginFailed
	}
	var answer struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &answer) != nil || answer.Token == "" {
		return ErrLoginFailed
	}
	c.token = answer.Token
	return nil
}

// Config is what the demo/tests read from the chemotionapi test config.
type Config struct{ URL, User, Password string }

// LoadTestConfig reads ELN_URL/ELN_USER/ELN_PASS from a JSON file.
func LoadTestConfig(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var data struct {
		URL  string `json:"ELN_URL"`
		User string `json:"ELN_USER"`
		Pass string `json:"ELN_PASS"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return Config{}, err
	}
	return Config{URL: data.URL, User: data.User, Password: data.Pass}, nil
}

// Authenticate uses CHEMASSISTENT_ELN_TOKEN when set, else user/password.
// It returns "token" or "password" naming the method used.
func (c *Client) Authenticate(ctx context.Context, cfg Config) (string, error) {
	if token := os.Getenv(TokenEnv); token != "" {
		c.SetToken(token)
		return "token", nil
	}
	return "password", c.Login(ctx, cfg.User, cfg.Password)
}
