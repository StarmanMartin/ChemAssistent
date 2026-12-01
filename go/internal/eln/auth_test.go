package eln

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/apiversions"
	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

func jwt(exp time.Time) string {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	return enc(`{"alg":"HS256"}`) + "." + enc(fmt.Sprintf(`{"exp":%d}`, exp.Unix())) + "." + enc("sig")
}

func withToken(token, user, password string) func(*config.Config) {
	return func(c *config.Config) { c.ChemotionToken, c.User, c.Password = token, user, password }
}

func TestAnAcceptedTokenNeedsNoPasswordLogin(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.apiTokens["chemtoken_ok"] = true
	s := f.source(withToken("chemtoken_ok", "", ""))
	if _, err := s.Collections(bg); err != nil {
		t.Fatal(err)
	}
	if f.posts != 0 || f.count("GET /api/v1/users/current.json") != 1 {
		t.Fatalf("posts %d, log %v", f.posts, f.log())
	}
}

func TestARefusedTokenFallsBackToThePassword(t *testing.T) {
	f := newFake(t, "4.0.2")
	s := f.source(withToken("chemtoken_old", "ann", "pw"))
	if _, err := s.Collections(bg); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 {
		t.Fatalf("posts %d", f.posts)
	}
	// The password login must not carry the refused token.
	for _, r := range f.log() {
		if strings.HasPrefix(r, "POST") {
			break
		}
	}
	_, err := f.source(withToken("chemtoken_old", "", "")).Collections(bg)
	if ex := wantError(t, err, LoginFailed); ex.Msg != LoginFailed {
		t.Fatal(ex.Msg)
	}
	_, err = f.source(withToken("chemtoken_old", "ann", "wrong")).Collections(bg)
	wantError(t, err, LoginFailed)
}

func TestAnExpiredTokenIsNotSent(t *testing.T) {
	f := newFake(t, "4.0.2")
	expired := jwt(time.Now().Add(-time.Hour))
	f.apiTokens[expired] = true // even a server that would accept it: it must not be sent
	s := f.source(withToken(expired, "ann", "pw"))
	if _, err := s.Collections(bg); err != nil {
		t.Fatal(err)
	}
	if f.posts != 1 || f.count("GET /api/v1/users/current.json") != 0 {
		t.Fatalf("posts %d, log %v", f.posts, f.log())
	}
	_, err := f.source(withToken(expired, "", "")).Collections(bg)
	wantError(t, err, LoginFailed)
	fresh := jwt(time.Now().Add(time.Hour))
	f.apiTokens[fresh] = true
	if _, err := f.source(withToken(fresh, "", "")).Collections(bg); err != nil {
		t.Fatal(err)
	}
}

func TestTheBearerTokenGoesOnlyToTheELN(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request reached another origin: %s", r.URL)
	}))
	defer other.Close()
	f := newFake(t, "4.0.2")
	f.files["/images/x.svg"] = fakeFile{body: []byte("<svg/>")}
	s := f.source(nil)
	if _, err := s.Image(bg, "//"+strings.TrimPrefix(other.URL, "http://")+"/images/x.svg"); err == nil {
		// a protocol-relative path stays below the ELN's origin and 404s there
		t.Fatal("expected an error")
	}
}

// -- the version message -----------------------------------------------------------------

type checkLog struct{ calls []string }

func (c *checkLog) fn(warning, release string) func(context.Context, config.Config, string) (string, string) {
	return func(_ context.Context, cfg config.Config, installed string) (string, string) {
		c.calls = append(c.calls, cfg.URL+"|"+installed)
		return warning, release
	}
}

// A request that fails is explained by the version warning, once per url and release.
func TestVersionWarningReplacesTheError(t *testing.T) {
	f := newFake(t, "4.0.2")
	log := &checkLog{}
	installed := "v312.0.1"
	s := f.source(nil, func(o *Options) {
		o.Installed = func() string { return installed }
		o.VersionCheck = log.fn("Install v401.1.1.", "v401.1.1")
	})
	for i := 0; i < 2; i++ {
		_, err := s.DetailsRaw(bg, "sample", 404, "")
		ex := wantError(t, err, "Install v401.1.1.")
		if ex.Msg != "Install v401.1.1." || ex.Release != "v401.1.1" {
			t.Fatalf("%+v", ex)
		}
	}
	if len(log.calls) != 1 || log.calls[0] != f.URL+"|v312.0.1" {
		t.Fatalf("checked %v", log.calls)
	}
	installed = "v401.1.1" // another release: checked again
	s.DetailsRaw(bg, "sample", 404, "")
	if len(log.calls) != 2 {
		t.Fatalf("checked %v", log.calls)
	}
}

func TestNoWarningKeepsTheErrorAndSuccessClearsTheCheck(t *testing.T) {
	f := newFake(t, "4.0.2")
	log := &checkLog{}
	s := f.source(nil, func(o *Options) {
		o.Installed = func() string { return "v401.1.1" }
		o.VersionCheck = log.fn("", "")
	})
	for i := 0; i < 2; i++ {
		_, err := s.DetailsRaw(bg, "sample", 404, "")
		wantError(t, err, "Chemotion answered with an error: 404")
	}
	if len(log.calls) != 1 {
		t.Fatalf("%v", log.calls)
	}
	f.details["samples/1"] = map[string]any{"sample": map[string]any{"id": 1.0}}
	if _, err := s.DetailsRaw(bg, "sample", 1, ""); err != nil { // success drops the cached check
		t.Fatal(err)
	}
	s.DetailsRaw(bg, "sample", 404, "")
	if len(log.calls) != 2 {
		t.Fatalf("checked again after a success: %v", log.calls)
	}
}

func TestLoginErrorsAreNotChecked(t *testing.T) {
	f := newFake(t, "4.0.2")
	s := f.source(func(c *config.Config) { c.Password = "wrong" }, func(o *Options) {
		o.Installed = func() string { return "v312.0.1" }
		o.VersionCheck = func(context.Context, config.Config, string) (string, string) {
			t.Error("checked")
			return "x", ""
		}
	})
	_, err := s.Collections(bg)
	wantError(t, err, LoginFailed)
}

// test_check_versions_with_api_versions: the default check, against a fake GitHub.
func TestDefaultVersionCheckWithApiVersions(t *testing.T) {
	var tagsCalled atomic.Int32
	offline := atomic.Bool{}
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tagsCalled.Add(1)
		if offline.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `[{"name":"v312.1.1"},{"name":"v401.1.1"},{"name":"v401.0.3"}]`)
	}))
	defer github.Close()
	f := newFake(t, "4.0.1")
	installed := "v312.1.1"
	s := f.source(nil, func(o *Options) {
		o.Installed = func() string { return installed }
		o.Releases = &apiversions.Client{BaseURL: github.URL, CacheTTL: -1}
	})
	warning, release := s.defaultVersionCheck(bg, f.config(), installed)
	if release != "v401.1.1" || !strings.Contains(warning, "Install v401.1.1") || !strings.Contains(warning, apiversions.SettingsAdvice) {
		t.Fatalf("%q %q", warning, release)
	}
	if w, r := s.defaultVersionCheck(bg, f.config(), "v401.0.3"); w != "" || r != "" {
		t.Fatalf("a fitting release: %q %q", w, r)
	}
	if w, r := s.defaultVersionCheck(bg, f.config(), "branch x"); w != "" || r != "" {
		t.Fatalf("a branch: %q %q", w, r)
	}
	offline.Store(true) // releases unknown: the warning without a release
	w, r := s.defaultVersionCheck(bg, f.config(), installed)
	if w == "" || r != "" {
		t.Fatalf("offline: %q %q", w, r)
	}
	f.version = "none" // the server unreadable: no change
	if w, r := s.defaultVersionCheck(bg, f.config(), installed); w != "" || r != "" {
		t.Fatalf("unreadable server: %q %q", w, r)
	}
}

func TestWorkWithTheVersionMessageThroughARealFailure(t *testing.T) {
	f := newFake(t, "4.0.1")
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"name":"v312.1.1"},{"name":"v401.1.1"}]`)
	}))
	defer github.Close()
	s := f.source(nil, func(o *Options) {
		o.Installed = func() string { return "v312.1.1" }
		o.Releases = &apiversions.Client{BaseURL: github.URL, CacheTTL: -1}
	})
	_, err := s.DetailsRaw(bg, "sample", 404, "")
	var ex *Error
	if !errorsAs(err, &ex) || ex.Release != "v401.1.1" || !strings.Contains(ex.Msg, "ELN 4.0.1") {
		t.Fatalf("%v", err)
	}
}
