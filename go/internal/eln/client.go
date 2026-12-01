package eln

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/views"
)

// Line is the ELN release line: collections and shared listings differ.
type Line int

const (
	LineUnknown Line = iota
	Line3            // ELN 3.x (chemotionapi v312): roots.json, syncCollections, sync_collection_id
	Line4            // ELN 4.x (chemotionapi v401/v402): /collections/ with own + shared_with_me
)

func (l Line) String() string {
	switch l {
	case Line3:
		return "ELN 3.x"
	case Line4:
		return "ELN 4.x"
	}
	return "unknown"
}

const (
	userAgent       = "Mozilla/5.0" // as chemotion_api's session header
	currentUserPath = "/api/v1/users/current.json"
	// retries is the number of attempts for a read (chemotion_api DEFAULT_RETRIES).
	retries = 3
)

// Client is bound to one ELN origin; the bearer token is only ever sent there.
// It is safe for concurrent use once the token is set.
type Client struct {
	base  string
	http  *http.Client
	token string
	// Line is detected from /about; LineUnknown until DetectLine ran.
	Line Line
	// ELNVersion is the version read by DetectLine ("4.0.2").
	ELNVersion string
	// Backoff is the wait before retry n, times n (chemotion_api: 1 s).
	Backoff time.Duration
}

// NewClient creates a client; verifyTLS=false disables certificate checks (config verify_tls).
func NewClient(baseURL string, verifyTLS bool) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	if !verifyTLS {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user's explicit choice (verify_tls)
	}
	return &Client{base: trimSlash(baseURL), http: &http.Client{Transport: transport}, Backoff: time.Second}
}

// BaseURL is the ELN's origin without a trailing slash.
func (c *Client) BaseURL() string { return c.base }

// SetToken is Instance.login_token: the token is not checked.
func (c *Client) SetToken(token string) { c.token = token }

// ResetToken forgets the token (a refused one must not go with the password login).
func (c *Client) ResetToken() { c.token = "" }

// jwtExpiry reads the exp claim of a JWT without verifying it (false for other tokens).
func jwtExpiry(token string) (time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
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

// isPublic: these routes are sent without the token check (chemotion_api _assert_token_not_expired).
func isPublic(path string) bool {
	path = "/" + strings.TrimLeft(path, "/")
	return strings.HasPrefix(path, "/api/v1/public/") || strings.TrimRight(path, "/") == "/about"
}

// assertNotExpired refuses to send a bearer token whose own exp claim has passed.
func (c *Client) assertNotExpired(path string) error {
	if c.token == "" || isPublic(path) {
		return nil
	}
	if exp, ok := jwtExpiry(c.token); ok && !exp.After(time.Now()) {
		return &unauthorizedError{fmt.Sprintf("The login token expired at %s. Log in again (Instance.login) or supply a fresh token (Instance.login_token).",
			exp.UTC().Format("2006-01-02 15:04 UTC"))}
	}
	return nil
}

func (c *Client) target(path string, query url.Values) string {
	target := c.base + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return target
}

// permanent reports transport errors that a second attempt would repeat
// (certificate and proxy failures: configuration, not a transient fault).
func permanent(err error) bool {
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verify *tls.CertificateVerificationError
	return errors.As(err, &unknown) || errors.As(err, &hostname) || errors.As(err, &invalid) || errors.As(err, &verify)
}

// do sends a GET with the session headers. Transport failures are retried
// (reads are idempotent: 3 attempts, waiting 1 s, then 2 s, like chemotion_api);
// an HTTP error status is an answer and returned as it is.
func (c *Client) do(ctx context.Context, path string, query url.Values) (*http.Response, error) {
	if err := c.assertNotExpired(path); err != nil {
		return nil, err
	}
	target := c.target(path, query)
	var last error
	for attempt := 1; attempt <= retries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, &ConnectError{err.Error()}
		}
		req.Header.Set("User-Agent", userAgent)
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		resp, err := c.http.Do(req)
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err() // cancelled or out of time: no retry (a read timeout is not repeated either)
		}
		if permanent(err) {
			return nil, &ConnectError{err.Error()}
		}
		last = err
		if attempt < retries {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * c.Backoff):
			}
		}
	}
	return nil, &ConnectError{fmt.Sprintf("Could not reach the server after %d attempts: %v", retries, last)}
}

var titleRe = regexp.MustCompile(`(?is)<title>(.*?)</title>`)

// snippet is the useful part of a response body (ChemotionRequestError._snippet).
func snippet(body []byte) string {
	text := toValidUTF8(body)
	runes := []rune(text) // Python slices characters: never cut a UTF-8 sequence
	head := text
	if len(runes) > 200 {
		head = string(runes[:200])
	}
	if strings.Contains(strings.ToLower(head), "<html") {
		if m := titleRe.FindStringSubmatch(text); m != nil {
			return strings.TrimSpace(m[1])
		}
		return "HTML error page"
	}
	if len(runes) > 500 {
		return string(runes[:500]) + "..."
	}
	return text
}

func (c *Client) statusError(resp *http.Response, path, context string) *HTTPError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return &HTTPError{Status: resp.StatusCode, Method: http.MethodGet, URL: c.target(path, nil), Snippet: snippet(body), Context: context}
}

// orderedJSON as the out of getJSON: the object is decoded with views.ParseJSON.
type orderedJSON map[string]any

// getJSON decodes a 200 JSON answer into out and returns the headers. A
// failure becomes an *HTTPError naming `context` ("listing sample of collection 10").
func (c *Client) getJSON(ctx context.Context, path string, query url.Values, context string, out any) (http.Header, error) {
	resp, err := c.do(ctx, path, query)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, c.statusError(resp, path, context)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &ConnectError{fmt.Sprintf("The answer of %s broke off: %v", path, err)}
	}
	if o, ok := out.(*orderedJSON); ok {
		parsed, err := views.ParseJSON(body)
		if err != nil {
			return nil, fmt.Errorf("%s: the answer is not JSON: %w", path, err)
		}
		*o = parsed
	} else if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return nil, fmt.Errorf("%s: the answer is not JSON: %w", path, err)
		}
	}
	return resp.Header, nil
}

// Ping is /api/v1/public/ping (204).
func (c *Client) Ping(ctx context.Context) error {
	resp, err := c.do(ctx, "/api/v1/public/ping", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return &ConnectError{"Could not ping the Chemotion instance: " + c.base}
	}
	return nil
}

var versionRe = regexp.MustCompile(`Version:\s*v?(\d+)\.(\d+)(?:\.(\d+))?`)

// DetectLine reads the ELN version from the public /about page and sets Line
// (major 3 or less: Line3, else Line4) and ELNVersion ("4.0.2").
func (c *Client) DetectLine(ctx context.Context) error {
	resp, err := c.do(ctx, "/about", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2_000_000))
	m := versionRe.FindSubmatch(body)
	if m == nil {
		return &ConnectError{fmt.Sprintf("Could not read the Chemotion version from /about (HTTP %d). Is this URL a Chemotion instance?", resp.StatusCode)}
	}
	major, _ := strconv.Atoi(string(m[1]))
	patch := string(m[3])
	if patch == "" {
		patch = "0"
	}
	c.ELNVersion = fmt.Sprintf("%s.%s.%s", m[1], m[2], patch)
	if major <= 3 {
		c.Line = Line3
	} else {
		c.Line = Line4
	}
	return nil
}

// LoginPassword is POST /api/v1/public/token with a form body: 201 and {"token"}.
// It is the only non-GET request of the package and is never retried. A
// refused login is an unauthorized error.
func (c *Client) LoginPassword(ctx context.Context, user, password string) error {
	form := url.Values{"username": {user}, "password": {password}}
	target := c.base + "/api/v1/public/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return &ConnectError{err.Error()}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &ConnectError{"Could not reach the server; the POST was not retried, so it may or may not have been applied: " + err.Error()}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		return &unauthorizedError{"Could not login!!"}
	}
	var answer struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &answer) != nil || answer.Token == "" {
		return &unauthorizedError{"Could not login!!"}
	}
	c.token = answer.Token
	return nil
}

// TokenAccepted sends the token to GET /api/v1/users/current.json: true on 200.
func (c *Client) TokenAccepted(ctx context.Context) (bool, error) {
	resp, err := c.do(ctx, currentUserPath, nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode == http.StatusOK, nil
}

// Authenticate is chemotion_runner.login: the API token first (it is not
// checked by SetToken, so one request does), user and password when there is
// no token or the ELN refused it. A refusal is an unauthorized error.
func (c *Client) Authenticate(ctx context.Context, user, password, token string) error {
	token = strings.TrimSpace(token)
	if token != "" {
		c.SetToken(token)
		accepted, err := c.TokenAccepted(ctx)
		if err != nil {
			// e.g. a JWT past its exp: refused like a 401 when there is a password to fall back to.
			if user == "" || password == "" || ctx.Err() != nil {
				return err
			}
			accepted = false
		}
		if accepted {
			return nil
		}
		if user == "" || password == "" {
			return &unauthorizedError{"the Chemotion API token was refused"}
		}
		c.ResetToken() // the password login must not carry the refused token
	}
	return c.LoginPassword(ctx, user, password)
}
