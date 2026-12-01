package eln

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNestByAncestry(t *testing.T) {
	p := func(v float64) *float64 { return &v }
	flat := []*rawCollection{
		{ID: 3, Label: "c", Ancestry: "/1/2/", Position: p(1)},
		{ID: 2, Label: "b", Ancestry: "/1/", Position: p(1)},
		{ID: 1, Label: "a", Ancestry: "/", Position: p(2)},
		{ID: 5, Label: "orphan-child", Ancestry: "/99/", Position: p(1)}, // parent not visible
		{ID: 4, Label: "z", Ancestry: "/", Position: p(1)},
	}
	roots := nest(flat)
	if len(roots) != 3 || roots[0].Label != "z" || roots[1].Label != "orphan-child" && roots[2].Label != "orphan-child" {
		t.Fatalf("roots: %+v", roots)
	}
	var a *rawCollection
	for _, r := range roots {
		if r.Label == "a" {
			a = r
		}
	}
	if a == nil || len(a.Children) != 1 || a.Children[0].Label != "b" || a.Children[0].Children[0].Label != "c" {
		t.Fatalf("nesting wrong: %+v", a)
	}
}

func TestNestBreaksCycles(t *testing.T) {
	flat := []*rawCollection{{ID: 1, Ancestry: "/2/"}, {ID: 2, Ancestry: "/1/"}}
	if roots := nest(flat); len(roots) == 0 {
		t.Fatal("a cycle must not make the tree vanish")
	}
}

// fakeELN is a minimal v4 server that records the methods it sees.
func fakeELN(t *testing.T, methods *[]string, version string) *httptest.Server {
	t.Helper()
	var logins atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/about", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<html><body>Version: v%s</body></html>", version)
	})
	mux.HandleFunc("/api/v1/public/token", func(w http.ResponseWriter, r *http.Request) {
		*methods = append(*methods, r.Method)
		r.ParseForm()
		if r.Form.Get("username") != "u" || r.Form.Get("password") != "p" {
			w.WriteHeader(401)
			return
		}
		logins.Add(1)
		w.WriteHeader(201)
		fmt.Fprint(w, `{"token":"tok"}`)
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			*methods = append(*methods, r.Method)
			if r.Header.Get("Authorization") != "Bearer tok" {
				w.WriteHeader(401)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/api/v1/collections/all", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"collection":{"id":9,"label":"All"}}`)
	}))
	mux.HandleFunc("/api/v1/collections/", auth(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"own":[{"id":9,"label":"All","ancestry":"/"},{"id":10,"label":"A","ancestry":"/"},{"id":11,"label":"B","ancestry":"/10/"}],
			"shared_with_me":[{"id":20,"label":"S","ancestry":"/"}]}`)
	}))
	mux.HandleFunc("/api/v1/samples.json", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("collection_id") != "11" || r.URL.Query().Get("page") != "2" {
			w.WriteHeader(400)
			return
		}
		w.Header().Set("X-Total", "25")
		w.Header().Set("X-Total-Pages", "3")
		fmt.Fprint(w, `{"samples":[{"id":1,"short_label":"X-1","name":"n"}]}`)
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestFlowAgainstFake(t *testing.T) {
	var methods []string
	srv := fakeELN(t, &methods, "4.0.2")
	c := New(srv.URL, true)
	ctx := context.Background()
	if err := c.Login(ctx, "u", "bad"); err != ErrLoginFailed {
		t.Fatalf("bad password: %v", err)
	}
	if err := c.Login(ctx, "u", "p"); err != nil {
		t.Fatal(err)
	}
	nodes, err := c.Collections(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 3 || nodes[0].Label != AllLabel || nodes[1].Children[0].Path != "A/B" || nodes[2].Label != SharedLabel {
		t.Fatalf("tree: %+v", nodes)
	}
	if !strings.HasSuffix(nodes[1].Children[0].URL, "/mydb/collection/11") {
		t.Fatal(nodes[1].Children[0].URL)
	}
	page, err := c.PageOf(ctx, Type{Name: "sample", URLSegment: "/api/v1/samples", ResultKey: "sample"}, 11, false, 2, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Total != 25 || !page.More || page.TotalPages != 3 {
		t.Fatalf("page: %+v", page)
	}
	for i, m := range methods {
		if m != "GET" && !(m == "POST" && i < 2) {
			t.Fatalf("unexpected %s at %d: %v", m, i, methods)
		}
	}
}

func TestTokenEnv(t *testing.T) {
	var methods []string
	srv := fakeELN(t, &methods, "4.0.2")
	t.Setenv(TokenEnv, "tok")
	c := New(srv.URL, true)
	how, err := c.Authenticate(context.Background(), Config{User: "x", Password: "y"})
	if err != nil || how != "token" {
		t.Fatal(how, err)
	}
	if _, err := c.Collections(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, m := range methods {
		if m == "POST" {
			t.Fatal("token auth must not POST a login")
		}
	}
}

func TestExpiredJWTRefusedBeforeRequest(t *testing.T) {
	// header.payload.sig with exp = 1
	c := New("http://127.0.0.1:1", true)
	c.SetToken("e30.eyJleHAiOjF9.sig")
	if _, err := c.Types(context.Background()); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("want expired error, got %v", err)
	}
}

func TestLine3UsesSyncCollectionID(t *testing.T) {
	var gotQuery string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/samples.json", func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		fmt.Fprint(w, `{"samples":[]}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := New(srv.URL, true)
	c.Line = Line3
	tp := Type{Name: "sample", URLSegment: "/api/v1/samples", ResultKey: "sample"}
	if _, err := c.PageOf(context.Background(), tp, 7, true, 1, 10); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gotQuery, "sync_collection_id=7") || strings.Contains(gotQuery, "&collection_id") {
		t.Fatal(gotQuery)
	}
	c.Line = Line4
	c.PageOf(context.Background(), tp, 7, true, 1, 10)
	if !strings.Contains(gotQuery, "collection_id=7") || strings.Contains(gotQuery, "sync_") {
		t.Fatal(gotQuery)
	}
}

func TestLine3Collections(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/collections/roots.json", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"collections":[{"id":1,"label":"A","children":[{"id":2,"label":"B","children":[]}]}]}`)
	})
	mux.HandleFunc("/api/v1/syncCollections/sync_remote_roots", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"syncCollections":[{"id":5,"label":"S","children":[]}]}`)
	})
	mux.HandleFunc("/api/v1/collections/all", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"collection":{"id":9}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := New(srv.URL, true)
	c.Line = Line3
	nodes, err := c.Collections(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if nodes[1].Children[0].Path != "A/B" || !strings.Contains(nodes[2].Children[0].URL, "/mydb/scollection/5") {
		t.Fatalf("%+v", nodes[2].Children[0])
	}
}

// Live tests: CHEMASSISTENT_ELN=1 and the chemotionapi test config (read-only).
func TestLive(t *testing.T) {
	if os.Getenv("CHEMASSISTENT_ELN") != "1" {
		t.Skip("set CHEMASSISTENT_ELN=1")
	}
	cfg, err := LoadTestConfig(os.ExpandEnv("$HOME/Deveolop/KIT/chemotionapi/tests/config.json"))
	if err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	c := New(cfg.URL, true)
	if _, _, err := c.DetectLine(ctx); err != nil {
		t.Skip("ELN not reachable: ", err)
	}
	if _, err := c.Authenticate(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	nodes, err := c.Collections(ctx)
	if err != nil || len(nodes) == 0 || nodes[0].Label != AllLabel {
		t.Fatal(nodes, err)
	}
	types, err := c.Types(ctx)
	if err != nil || len(types) == 0 || types[0].Name != "sample" {
		t.Fatal(types, err)
	}
	p, err := c.PageOf(ctx, types[0], *nodes[0].ID, false, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Items) == 0 {
		t.Skip("no samples in All")
	}
	s, err := c.Sample(ctx, int64(p.Items[0]["id"].(float64)))
	if err != nil || s["id"] == nil {
		t.Fatal(s, err)
	}
}
