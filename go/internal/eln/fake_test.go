package eln

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

type fakeFile struct {
	status int
	ctype  string
	body   []byte
	noLen  bool
}

// fakeELN is a Chemotion ELN: both release lines, as far as the Explorer needs them.
type fakeELN struct {
	*httptest.Server
	t       *testing.T
	version string // "4.0.2" or "3.1.2"

	mu           sync.Mutex
	users        map[string]string // user -> password
	apiTokens    map[string]bool   // accepted API tokens
	issued       map[string]bool   // tokens the login gave out
	requests     []string          // "GET /path?query", in order
	posts        int
	unauthorized int // the next n authenticated data requests answer 401

	own, shared []map[string]any // 4.x flat lists; for 3.x already nested
	allID       int
	classes     []map[string]any
	rows        map[string][]map[string]any // "<id>/<type>" (own) or "s<id>/<type>" (shared)
	noTotal     bool
	noAll       bool
	cutAfter    int                       // a file answer breaks off after this many bytes
	slowBody    time.Duration             // a file answer waits before its body
	slowLogin   time.Duration             // the password login waits this long before it answers
	details     map[string]map[string]any // "<route>/<id>" -> the answer
	rawDetails  map[string][]byte         // "<route>/<id>" -> the answer's bytes (key order kept), before details
	failOnce    map[string]bool           // a path answered 401 once (an expired session in the middle of a request)
	files       map[string]fakeFile       // path -> answer (images, attachments, thumbnails)
	listingKeys []string                  // the query of every listing
}

func newFake(t *testing.T, version string) *fakeELN {
	f := &fakeELN{t: t, version: version, users: map[string]string{"ann": "pw"}, apiTokens: map[string]bool{},
		issued: map[string]bool{}, allID: 9, rows: map[string][]map[string]any{},
		details: map[string]map[string]any{}, rawDetails: map[string][]byte{}, failOnce: map[string]bool{}, files: map[string]fakeFile{}}
	f.classes = []map[string]any{
		{"name": "reaction", "label": "Reaction", "is_generic": false, "is_active": true, "place": 2.0},
		{"name": "sample", "label": "Sample", "is_generic": false, "is_active": true, "place": 1.0},
		{"name": "wrk", "label": "Workflow", "is_generic": true, "is_active": true, "place": 100.0, "id": 3.0,
			"properties_template": map[string]any{"layers": map[string]any{}}},
		{"name": "alpha", "label": "Alpha", "is_generic": true, "is_active": true, "place": 100.0},
		{"name": "old", "label": "Old", "is_generic": true, "is_active": false, "place": 100.0},
		{"name": "generic_element", "label": "generic_element", "is_generic": true},
	}
	if strings.HasPrefix(version, "3.") {
		f.own = []map[string]any{
			{"id": 10.0, "label": "Project", "children": []any{map[string]any{"id": 12.0, "label": "Step 1"}}},
			{"id": 11.0, "label": "Other"},
		}
		f.shared = []map[string]any{{"id": 50.0, "label": "From Bob", "children": []any{map[string]any{"id": 51.0, "label": "Spectra"}}}}
	} else {
		f.own = []map[string]any{
			{"id": 9.0, "label": "All", "ancestry": "/", "position": 0.0},
			{"id": 10.0, "label": "Project", "ancestry": "/", "position": 1.0},
			{"id": 11.0, "label": "Other", "ancestry": "/", "position": 2.0},
			{"id": 12.0, "label": "Step 1", "ancestry": "/10/", "position": 1.0},
		}
		f.shared = []map[string]any{
			{"id": 50.0, "label": "From Bob", "ancestry": "/", "position": 1.0},
			{"id": 51.0, "label": "Spectra", "ancestry": "/50/", "position": 1.0},
		}
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeELN) config() config.Config {
	return config.Config{URL: f.URL, User: "ann", Password: "pw", VerifyTLS: true}
}

func (f *fakeELN) source(cfg func(*config.Config), opt ...func(*Options)) *Source {
	current := f.config()
	if cfg != nil {
		cfg(&current)
	}
	o := Options{LoadConfig: func() (config.Config, error) { return current, nil },
		SaveSetting: func(string, any) error { return nil }, Installed: func() string { return "" },
		RetryBackoff: time.Millisecond}
	for _, fn := range opt {
		fn(&o)
	}
	return NewSource(o)
}

func (f *fakeELN) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func (f *fakeELN) count(prefix string) int {
	n := 0
	for _, r := range f.log() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeELN) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeELN) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	entry := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		entry += "?" + r.URL.RawQuery
	}
	f.requests = append(f.requests, entry)
	f.mu.Unlock()
	path := r.URL.Path
	switch {
	case path == "/about":
		fmt.Fprintf(w, "<html><body><h4>Version: v%s</h4></body></html>", f.version)
		return
	case path == "/api/v1/public/ping":
		w.WriteHeader(http.StatusNoContent)
		return
	case path == "/api/v1/public/token" && r.Method == http.MethodPost:
		if f.slowLogin > 0 {
			time.Sleep(f.slowLogin)
		}
		f.mu.Lock()
		f.posts++
		f.mu.Unlock()
		_ = r.ParseForm()
		if pw, ok := f.users[r.PostForm.Get("username")]; !ok || pw != r.PostForm.Get("password") {
			http.Error(w, `{"error":"bad"}`, http.StatusUnauthorized)
			return
		}
		token := "jwt-" + r.PostForm.Get("username")
		f.mu.Lock()
		f.issued[token] = true
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		f.writeJSON(w, map[string]string{"token": token})
		return
	}
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	ok := f.issued[bearer] || f.apiTokens[bearer]
	inject := f.failOnce[path]
	delete(f.failOnce, path)
	if ok && path != "/api/v1/users/current.json" && f.unauthorized > 0 {
		f.unauthorized--
		inject = true
	}
	f.mu.Unlock()
	if !ok || inject {
		http.Error(w, `{"error":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	switch {
	case path == "/api/v1/users/current.json":
		f.writeJSON(w, map[string]any{"user": map[string]any{"id": 1}})
	case path == "/api/v1/collections/all" && f.noAll:
		f.writeJSON(w, map[string]any{"collection": nil})
	case path == "/api/v1/collections/all":
		f.writeJSON(w, map[string]any{"collection": map[string]any{"id": f.allID, "label": "All"}})
	case path == "/api/v1/collections/" && !strings.HasPrefix(f.version, "3."):
		f.writeJSON(w, map[string]any{"own": f.own, "shared_with_me": f.shared})
	case path == "/api/v1/collections/roots.json" && strings.HasPrefix(f.version, "3."):
		f.writeJSON(w, map[string]any{"collections": f.own})
	case path == "/api/v1/syncCollections/sync_remote_roots" && strings.HasPrefix(f.version, "3."):
		f.writeJSON(w, map[string]any{"syncCollections": f.shared})
	case path == "/api/v1/generic_elements/klasses.json":
		f.writeJSON(w, map[string]any{"klass": f.classes})
	case strings.HasSuffix(path, ".json") && r.URL.Query().Get("el_type") != "":
		f.listing(w, r)
	case strings.HasSuffix(path, ".json"):
		key := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/"), ".json")
		if raw, found := f.rawDetails[key]; found {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(raw)
			return
		}
		answer, found := f.details[key]
		if !found {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		f.writeJSON(w, answer)
	default:
		file, found := f.files[path]
		if !found {
			http.NotFound(w, r)
			return
		}
		if file.ctype != "" {
			w.Header().Set("Content-Type", file.ctype)
		}
		if file.status == 0 {
			file.status = 200
		}
		if !file.noLen {
			w.Header().Set("Content-Length", strconv.Itoa(len(file.body)))
		}
		w.WriteHeader(file.status)
		if f.slowBody > 0 {
			w.(http.Flusher).Flush()
			time.Sleep(f.slowBody)
		}
		if f.cutAfter > 0 && f.cutAfter < len(file.body) {
			_, _ = w.Write(file.body[:f.cutAfter])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler) // the connection breaks off
		}
		_, _ = w.Write(file.body)
	}
}

func (f *fakeELN) listing(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	f.listingKeys = append(f.listingKeys, r.URL.RawQuery)
	f.mu.Unlock()
	typ := q.Get("el_type")
	key := q.Get("collection_id") + "/" + typ
	if q.Get("sync_collection_id") != "" {
		key = "s" + q.Get("sync_collection_id") + "/" + typ
	}
	rows := f.rows[key]
	page, _ := strconv.Atoi(q.Get("page"))
	per, _ := strconv.Atoi(q.Get("per_page"))
	start := (page - 1) * per
	var part []map[string]any
	if start < len(rows) {
		part = rows[start:min(start+per, len(rows))]
	}
	if !f.noTotal {
		w.Header().Set("X-Total", strconv.Itoa(len(rows)))
	}
	w.Header().Set("X-Total-Pages", strconv.Itoa(max(1, (len(rows)+per-1)/per)))
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/"), ".json")
	resultKey := map[string]string{"samples": "samples", "reactions": "reactions", "generic_elements": "generic_elements",
		"cell_lines": "cell_lines"}[name]
	if resultKey == "" {
		resultKey = name
	}
	f.writeJSON(w, map[string]any{resultKey: part})
}

func samples(count int) []map[string]any {
	var out []map[string]any
	for n := 1; n <= count; n++ {
		out = append(out, map[string]any{"id": float64(n), "short_label": fmt.Sprintf("S-%d", n), "name": fmt.Sprintf("Sample %d", n),
			"updated_at": "2026-11-12", "molecule": map[string]any{"sum_formular": "C2H6O"}})
	}
	return out
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// newSlow is a server that does not answer within the test's time.
func newSlow(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func errorsAs(err error, target **Error) bool {
	for err != nil {
		if e, ok := err.(*Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
