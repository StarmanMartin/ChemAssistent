package eln

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

var bg = context.Background()

func ptr(n int64) *int64 { return &n }

func labels(nodes []*Node) []string {
	var out []string
	for _, n := range nodes {
		out = append(out, n.Label)
	}
	return out
}

func wantError(t *testing.T, err error, contains string) *Error {
	t.Helper()
	var ex *Error
	if !errors.As(err, &ex) {
		t.Fatalf("want an *Error containing %q, got %T %v", contains, err, err)
	}
	if !strings.Contains(ex.Msg, contains) {
		t.Fatalf("error %q does not contain %q", ex.Msg, contains)
	}
	return ex
}

// test_collection_tree, both lines
func TestCollectionTree(t *testing.T) {
	for _, version := range []string{"4.0.2", "3.1.2"} {
		t.Run(version, func(t *testing.T) {
			f := newFake(t, version)
			s := f.source(nil)
			nodes, err := s.Collections(bg)
			if err != nil {
				t.Fatal(err)
			}
			if got := labels(nodes); !reflect.DeepEqual(got, []string{"All", "Project", "Other", "Shared with me"}) {
				t.Fatalf("labels %v", got)
			}
			all := nodes[0]
			if *all.ID != 9 || all.Path != "All" || all.Shared || all.URL != f.URL+"/mydb/collection/9" || len(all.Children) != 0 {
				t.Fatalf("All: %+v", all)
			}
			step := nodes[1].Children[0]
			if *step.ID != 12 || step.Path != "Project/Step 1" || step.URL != f.URL+"/mydb/collection/12" || step.Shared {
				t.Fatalf("step: %+v", step)
			}
			shared := nodes[3]
			if shared.ID != nil || !shared.Shared || shared.URL != "" {
				t.Fatalf("shared root: %+v", shared)
			}
			bob := shared.Children[0]
			route := "collection"
			if version == "3.1.2" {
				route = "scollection" // the web client's own route for synced collections
			}
			if bob.Children[0].Path != "From Bob/Spectra" || !bob.Shared || bob.URL != f.URL+"/mydb/"+route+"/50" {
				t.Fatalf("bob: %+v", bob)
			}
			if k := KeyOf(bob); !k.Shared || k.ID != 50 {
				t.Fatalf("key %+v", k)
			}
			f.shared = nil
			nodes, _ = s.Collections(bg)
			if got := labels(nodes); !reflect.DeepEqual(got, []string{"All", "Project", "Other"}) {
				t.Fatalf("without shared: %v", got)
			}
			if version == "4.0.2" && f.count("GET /api/v1/collections/roots") != 0 {
				t.Fatal("4.x must not use roots.json")
			}
		})
	}
}

func TestNestByAncestry(t *testing.T) {
	flat := []*rawCollection{
		{ID: 1, Label: "a", Ancestry: "/", Position: new(float64)},
		{ID: 2, Label: "b", Ancestry: "/99/1/", Position: new(float64)},            // 99 is not visible: nearest visible is 1
		{ID: 3, Label: "orphan", Ancestry: "/77/"},                                 // no visible ancestor: top level
		{ID: 4, Label: "x", Ancestry: "/5/"}, {ID: 5, Label: "y", Ancestry: "/4/"}, // a cycle: both top level
		{ID: 6, Label: "leads into a cycle", Ancestry: "/4/"},
		{ID: 7, Label: "self", Ancestry: "/7/"},
	}
	roots := nestByAncestry(flat)
	var ids []int64
	for _, r := range roots {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []int64{1, 3, 4, 5, 7}) {
		// depth 1: 1,3,4,5,7 in id order (equal positions); 6 hangs below 4, 2 below 1.
		t.Fatalf("roots %v", ids)
	}
	if len(roots[0].Children) != 1 || roots[0].Children[0].ID != 2 {
		t.Fatal("2 belongs to 1 (nearest visible ancestor)")
	}
	if len(roots[2].Children) != 1 || roots[2].Children[0].ID != 6 {
		t.Fatal("6 keeps its parent 4: a node leading into a cycle is no root")
	}
}

func TestAccountWithoutAllCollection(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.noAll = true
	_, err := f.source(nil).Collections(bg)
	wantError(t, err, "no 'All' collection")
}

// test_types_in_the_elns_order
func TestTypesInTheElnsOrder(t *testing.T) {
	f := newFake(t, "4.0.2")
	types, err := f.source(nil).Types(bg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, ty := range types {
		got = append(got, ty.Name+"/"+ty.Label+"/"+map[bool]string{true: "g", false: "b"}[ty.Generic])
	}
	want := []string{"sample/Sample/b", "reaction/Reaction/b", "alpha/Alpha/g", "wrk/Workflow/g"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// ELN 4.0.2's klasses.json does not list "sample" (Chemotion/ChemotionAPI#71).
func TestSampleTheServerOmitsIsAdded(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.classes = f.classes[:1] // reaction only
	types, err := f.source(nil).Types(bg)
	if err != nil {
		t.Fatal(err)
	}
	if len(types) != 2 || types[0].Name != "sample" || types[0].Label != "Sample" || !types[0].Shown {
		t.Fatalf("%+v", types)
	}
	f.rows["10/sample"] = samples(2)
	page, err := f.source(nil).Page(bg, Collection{ID: ptr(10)}, "sample", 1, 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("%v %+v", err, page)
	}
}

// test_shown_types_and_saving_the_choice
func TestShownTypesAndSavingTheChoice(t *testing.T) {
	f := newFake(t, "4.0.2")
	var chosen []string
	s := f.source(func(c *config.Config) { c.ExplorerTypes = chosen })
	shown := func() []string {
		types, err := s.Types(bg)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, ty := range types {
			if ty.Shown {
				out = append(out, ty.Name)
			}
		}
		return out
	}
	if got := shown(); !reflect.DeepEqual(got, []string{"sample", "reaction"}) { // DefaultTypes
		t.Fatalf("defaults: %v", got)
	}
	// A chosen list is read afresh for every request.
	var saved [][]string
	var fail error
	current := f.config()
	s = NewSource(Options{LoadConfig: func() (config.Config, error) { return current, nil }, Installed: func() string { return "" },
		SaveSetting: func(key string, value any) error {
			if key != "explorer_types" {
				t.Fatalf("key %q", key)
			}
			if fail != nil {
				return fail
			}
			saved = append(saved, value.([]string))
			return nil
		}})
	current.ExplorerTypes = []string{"wrk", "elsewhere"}
	if got := shown(); !reflect.DeepEqual(got, []string{"wrk"}) {
		t.Fatalf("chosen: %v", got)
	}
	if err := s.SaveTypes([]string{"sample", "alpha"}, []string{"sample", "reaction", "alpha", "wrk"}); err != nil {
		t.Fatal(err)
	}
	// "elsewhere" is no type of this server: kept for the server that has it.
	if !reflect.DeepEqual(saved, [][]string{{"sample", "alpha", "elsewhere"}}) {
		t.Fatalf("saved %v", saved)
	}
	fail = errors.New("the settings cannot be saved now: locked")
	err := s.SaveTypes(nil, []string{"sample"})
	wantError(t, err, "not saved: the settings cannot be saved now")
	// Nothing chosen yet: the defaults stay for the types the server lacks.
	current.ExplorerTypes = nil
	s2 := NewSource(Options{LoadConfig: func() (config.Config, error) { return current, nil }, Installed: func() string { return "" },
		SaveSetting: func(key string, value any) error { saved = append(saved, value.([]string)); return nil }})
	_ = s2.opt.SaveSetting
	saved = nil
	if _, err := f.source(nil).Types(bg); err != nil {
		t.Fatal(err)
	}
	if err := s2.SaveTypes([]string{"reaction"}, []string{"sample", "reaction"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, [][]string{{"reaction", "research_plan", "wellplate", "screen"}}) {
		t.Fatalf("saved %v", saved)
	}
}

// test_pages_of_ten_with_more
func TestPagesOfTenWithMore(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.rows["10/sample"] = samples(12)
	s := f.source(nil)
	coll := Collection{ID: ptr(10)}
	first, err := s.Page(bg, coll, "sample", 1, PerPage)
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != 12 || !first.More || first.Page != 1 || len(first.Items) != 10 {
		t.Fatalf("%+v", first)
	}
	want := Row{ID: 1, Type: "sample", ShortLabel: "S-1", Name: "Sample 1", UpdatedAt: "2026-11-12",
		URL:     f.URL + "/mydb/collection/10/sample/1",
		Tooltip: "Sample S-1\nSample 1\nid 1\nFormula C2H6O\nUpdated 2026-11-12"}
	if first.Items[0] != want {
		t.Fatalf("%+v", first.Items[0])
	}
	second, _ := s.Page(bg, coll, "sample", 2, PerPage)
	if second.Total != 12 || second.More || len(second.Items) != 2 || second.Items[0].ID != 11 {
		t.Fatalf("%+v", second)
	}
	empty, err := s.Page(bg, coll, "reaction", 1, PerPage)
	if err != nil || len(empty.Items) != 0 || empty.Total != 0 || empty.More {
		t.Fatalf("%v %+v", err, empty)
	}
	sharedRoot, err := s.Page(bg, Collection{Shared: true}, "sample", 1, PerPage)
	if err != nil || len(sharedRoot.Items) != 0 {
		t.Fatalf("%v %+v", err, sharedRoot)
	}
	_, err = s.Page(bg, coll, "nope", 1, PerPage)
	wantError(t, err, "no element type 'nope'")
	q := f.listingKeys[0]
	for _, part := range []string{"collection_id=10", "el_type=sample", "page=1", "per_page=10", "filter_created_at=false", "product_only=false"} {
		if !strings.Contains(q, part) {
			t.Errorf("query %q lacks %s", q, part)
		}
	}
}

// test_page_without_total_uses_the_page_count
func TestPageWithoutTotalUsesThePageCount(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.noTotal = true
	f.rows["10/sample"] = samples(12)
	s := f.source(nil)
	one, _ := s.Page(bg, Collection{ID: ptr(10)}, "sample", 1, PerPage)
	two, _ := s.Page(bg, Collection{ID: ptr(10)}, "sample", 2, PerPage)
	if !one.More || two.More {
		t.Fatalf("%+v %+v", one, two)
	}
	if one.Total != 11 || two.Total != 12 {
		t.Fatalf("estimated totals %d %d", one.Total, two.Total)
	}
}

// test_shared_collections_per_api_line
func TestSharedCollectionsPerApiLine(t *testing.T) {
	for _, line := range []string{"3.1.2", "4.0.2"} {
		t.Run(line, func(t *testing.T) {
			f := newFake(t, line)
			f.rows["s51/sample"] = samples(1) // 3.x: a sync collection
			f.rows["51/sample"] = samples(1)  // 4.x: by id
			s := f.source(nil)
			own, err := s.Page(bg, Collection{ID: ptr(10)}, "sample", 1, PerPage)
			if err != nil || len(own.Items) != 0 {
				t.Fatalf("%v %+v", err, own)
			}
			shared, err := s.Page(bg, Collection{ID: ptr(51), Shared: true}, "sample", 1, PerPage)
			if err != nil || len(shared.Items) != 1 {
				t.Fatalf("%v %+v", err, shared)
			}
			sync := line == "3.1.2"
			last := f.listingKeys[1]
			hasSync := strings.Contains(last, "sync_collection_id=51")
			plain := strings.HasPrefix(last, "collection_id=51&")
			if sync && (!hasSync || plain) || !sync && (hasSync || !plain) {
				t.Fatalf("query %q", last)
			}
			route := "collection"
			if sync {
				route = "scollection"
			}
			if shared.Items[0].URL != f.URL+"/mydb/"+route+"/51/sample/1" {
				t.Fatalf("url %s", shared.Items[0].URL)
			}
		})
	}
}

// test_logs_in_again_after_401_and_on_config_changes
func TestLogsInAgainAfter401AndOnConfigChanges(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.rows["10/sample"] = samples(3)
	f.users["bob"] = "pw2"
	current := f.config()
	s := NewSource(Options{LoadConfig: func() (config.Config, error) { return current, nil }, Installed: func() string { return "" },
		RetryBackoff: time.Millisecond})
	page := func() (*PageResult, error) { return s.Page(bg, Collection{ID: ptr(10)}, "sample", 1, PerPage) }
	page()
	page()
	if f.posts != 1 {
		t.Fatalf("logins %d", f.posts)
	}
	f.unauthorized = 1
	if p, err := page(); err != nil || len(p.Items) != 3 || f.posts != 2 {
		t.Fatalf("%v %+v %d", err, p, f.posts)
	}
	f.unauthorized = 2
	_, err := page()
	wantError(t, err, "401")
	f.unauthorized = 0
	current.User, current.Password = "bob", "pw2"
	if _, err := s.Types(bg); err != nil {
		t.Fatal(err)
	}
	before := f.posts
	current.VerifyTLS = false // another TLS setting: a new login
	if _, err := s.Types(bg); err != nil || f.posts != before+1 {
		t.Fatalf("%v %d", err, f.posts)
	}
}

// test_errors_are_readable
func TestErrorsAreReadable(t *testing.T) {
	f := newFake(t, "4.0.2")
	missing := NewSource(Options{LoadConfig: func() (config.Config, error) { return config.Config{}, errors.New("Chemotion URL is missing") },
		Installed: func() string { return "" }})
	_, err := missing.Collections(bg)
	wantError(t, err, "not set up yet")
	wantError(t, err, "URL is missing")

	s := f.source(func(c *config.Config) { c.Password = "wrong" })
	_, err = s.Collections(bg)
	if ex := wantError(t, err, "Login to Chemotion failed"); ex.Msg != LoginFailed {
		t.Fatal(ex.Msg)
	}

	url := f.URL
	f.Close()
	s = NewSource(Options{LoadConfig: func() (config.Config, error) {
		return config.Config{URL: url, User: "ann", Password: "pw", VerifyTLS: true}, nil
	}, Installed: func() string { return "" }, RetryBackoff: time.Millisecond})
	_, err = s.Collections(bg)
	wantError(t, err, "Cannot connect to Chemotion at "+url+": Could not reach the server after 3 attempts")
}

func TestServerThatIsNoChemotion(t *testing.T) {
	f := newFake(t, "none")
	_, err := f.source(nil).Collections(bg)
	wantError(t, err, "Cannot connect to Chemotion at "+f.URL+": Could not read the Chemotion version from /about")
}

func TestRequestTimeoutIsAnExplorerError(t *testing.T) {
	// A server that never answers: the ping hangs.
	slow := newSlow(t)
	s2 := NewSource(Options{LoadConfig: func() (config.Config, error) {
		return config.Config{URL: slow, User: "a", Password: "b", VerifyTLS: true}, nil
	}, Installed: func() string { return "" }, RequestTimeout: 50 * time.Millisecond})
	_, err := s2.Collections(bg)
	wantError(t, err, "Chemotion did not answer within 0.05 s.")
}

func TestCancelledContextIsReturnedAsItIs(t *testing.T) {
	f := newFake(t, "4.0.2")
	ctx, cancel := context.WithCancel(bg)
	cancel()
	_, err := f.source(nil).Collections(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
}

func TestMentionTextAndDetailRows(t *testing.T) {
	collection := &Node{ID: ptr(10), Path: `Project/Step "1"`}
	item := &Row{ID: 345, Type: "sample", ShortLabel: "API-12", Name: "Benzaldehyde"}
	if got := MentionText("Sample", item, collection); got != `sample API-12 "Benzaldehyde" (sample id 345 in collection "Project/Step \"1\"")` {
		t.Fatal(got)
	}
	plan := &Row{ID: 1, Type: "research_plan"}
	if got := MentionText("Research Plan", plan, &Node{ID: ptr(51), Path: "Bob/Spectra", Shared: true}); got != `research plan (research_plan id 1 in shared collection "Bob/Spectra")` {
		t.Fatal(got)
	}
	if got := MentionText("", nil, collection); got != `collection "Project/Step \"1\"" (id 10)` {
		t.Fatal(got)
	}
	rows := DetailRows(Described{TypeLabel: "Sample", ShortLabel: "API-1", Collection: "A/B", ID: ptr(7)})
	if !reflect.DeepEqual(rows, []DetailRow{{"Type", "Sample"}, {"Short label", "API-1"}, {"Collection", "A/B"}, {"ID", "7"}}) {
		t.Fatalf("%v", rows)
	}
	rows = DetailRows(Described{Shared: true, Name: "Water"})
	if !reflect.DeepEqual(rows, []DetailRow{{"Name", "Water"}, {"Shared", "yes"}}) {
		t.Fatalf("%v", rows)
	}
	if rows := DetailRows(Described{}); len(rows) != 0 {
		t.Fatal(rows)
	}
	if rows := DetailRows(Described{ID: ptr(0)}); !reflect.DeepEqual(rows, []DetailRow{{"ID", "0"}}) {
		t.Fatal(rows)
	}
}

func TestElementNamesFallBackToTheMolecule(t *testing.T) {
	if got := ElementName(map[string]any{"name": "", "molecule": map[string]any{"iupac_name": "ethanol"}}); got != "ethanol" {
		t.Fatal(got)
	}
	if got := ElementName(map[string]any{"name": nil, "showed_name": " EtOH "}); got != "EtOH" {
		t.Fatal(got)
	}
	if got := ElementName(map[string]any{}); got != "" {
		t.Fatal(got)
	}
}

// A generic (LabIMotion) type is listed from /generic_elements with its own key.
func TestPageOfAGenericType(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.rows["10/wrk"] = []map[string]any{{"id": 4.0, "short_label": "API-WRK4", "name": "Run 4", "updated_at": "2026-01-02"}}
	page, err := f.source(nil).Page(bg, Collection{ID: ptr(10)}, "wrk", 1, PerPage)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("%v %+v", err, page)
	}
	row := page.Items[0]
	if row.Tooltip != "Workflow API-WRK4\nRun 4\nid 4\nUpdated 2026-01-02" || row.URL != f.URL+"/mydb/collection/10/wrk/4" {
		t.Fatalf("%+v", row)
	}
	if got := f.listingKeys[0]; !strings.Contains(got, "el_type=wrk") {
		t.Fatal(got)
	}
	if f.count("GET /api/v1/generic_elements.json") != 1 {
		t.Fatalf("%v", f.log())
	}
}

func TestRequestsMayRunConcurrently(t *testing.T) {
	f := newFake(t, "4.0.2")
	f.rows["10/sample"] = samples(30)
	s := f.source(nil)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			switch i % 3 {
			case 0:
				if _, err := s.Types(bg); err != nil {
					t.Error(err)
				}
			case 1:
				if _, err := s.Page(bg, Collection{ID: ptr(10)}, "sample", i%3+1, PerPage); err != nil {
					t.Error(err)
				}
			default:
				if _, err := s.Collections(bg); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	if f.posts != 1 {
		t.Fatalf("one login for all: %d", f.posts)
	}
}
