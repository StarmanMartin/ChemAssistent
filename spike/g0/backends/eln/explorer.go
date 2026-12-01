package eln

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Node is a collection tree node as the Python Explorer returns it.
type Node struct {
	ID       *int64 // nil for "Shared with me"
	Label    string
	Path     string
	Shared   bool
	URL      string
	Children []*Node
}

// rawCollection is one entry of /api/v1/collections/ (v4) or roots.json (v3).
type rawCollection struct {
	ID       int64            `json:"id"`
	Label    string           `json:"label"`
	Ancestry string           `json:"ancestry"`
	Position *float64         `json:"position"`
	Children []*rawCollection `json:"children"` // v3 only: already nested
}

const (
	AllLabel    = "All"
	SharedLabel = "Shared with me"
)

// nest ports nest_by_ancestry: attach every entry to its nearest present ancestor.
func nest(flat []*rawCollection) []*rawCollection {
	byID := map[int64]*rawCollection{}
	for _, c := range flat {
		c.Children = nil
		byID[c.ID] = c
	}
	depth := func(c *rawCollection) int { return len(splitAncestry(c.Ancestry)) }
	pos := func(c *rawCollection) float64 {
		if c.Position == nil {
			return 0
		}
		return *c.Position
	}
	parent := map[int64]int64{}
	for _, c := range flat {
		ids := splitAncestry(c.Ancestry)
		for i := len(ids) - 1; i >= 0; i-- {
			if _, ok := byID[ids[i]]; ok && ids[i] != c.ID {
				parent[c.ID] = ids[i]
				break
			}
		}
	}
	// Break cycles: a node whose parent chain returns to itself becomes top-level.
	for id := range parent {
		seen := map[int64]bool{id: true}
		for cur := id; ; {
			p, ok := parent[cur]
			if !ok {
				break
			}
			if seen[p] {
				delete(parent, id)
				break
			}
			seen[p] = true
			cur = p
		}
	}
	sorted := append([]*rawCollection(nil), flat...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if depth(a) != depth(b) {
			return depth(a) < depth(b)
		}
		if pos(a) != pos(b) {
			return pos(a) < pos(b)
		}
		return a.ID < b.ID
	})
	var roots []*rawCollection
	for _, c := range sorted {
		if p, ok := parent[c.ID]; ok {
			byID[p].Children = append(byID[p].Children, c)
		} else {
			roots = append(roots, c)
		}
	}
	return roots
}

func splitAncestry(a string) []int64 {
	var ids []int64
	for _, p := range strings.Split(a, "/") {
		if p == "" {
			continue
		}
		if n, err := strconv.ParseInt(p, 10, 64); err == nil {
			ids = append(ids, n)
		}
	}
	return ids
}

// Collections is ExplorerSource.collections(): "All", own tree, "Shared with me".
// Line4: GET /api/v1/collections/ + /api/v1/collections/all.
// Line3: GET /api/v1/collections/roots.json + /syncCollections/sync_remote_roots + /collections/all.
func (c *Client) Collections(ctx context.Context) ([]*Node, error) {
	if c.Line == LineUnknown {
		if _, _, err := c.DetectLine(ctx); err != nil {
			return nil, err
		}
	}
	var all struct {
		Collection *rawCollection `json:"collection"`
	}
	var own, shared []*rawCollection
	if c.Line == Line3 {
		var roots struct {
			Collections []*rawCollection `json:"collections"`
		}
		if _, err := c.getJSON(ctx, "/api/v1/collections/roots.json", nil, &roots); err != nil {
			return nil, err
		}
		var sync struct {
			SyncCollections []*rawCollection `json:"syncCollections"`
		}
		if _, err := c.getJSON(ctx, "/api/v1/syncCollections/sync_remote_roots", nil, &sync); err != nil {
			return nil, err
		}
		own, shared = roots.Collections, sync.SyncCollections // already nested
	} else {
		var listing struct {
			Own          []*rawCollection `json:"own"`
			SharedWithMe []*rawCollection `json:"shared_with_me"`
		}
		if _, err := c.getJSON(ctx, "/api/v1/collections/", nil, &listing); err != nil {
			return nil, err
		}
		own, shared = nest(listing.Own), nest(listing.SharedWithMe)
	}
	if _, err := c.getJSON(ctx, "/api/v1/collections/all", nil, &all); err != nil {
		return nil, err
	}
	if all.Collection == nil {
		return nil, fmt.Errorf("this account has no 'All' collection")
	}
	root := all.Collection.ID
	// v4: 'All' is not its own child.
	var filtered []*rawCollection
	for _, col := range own {
		if col.ID != root {
			filtered = append(filtered, col)
		}
	}
	own = filtered
	host := c.base
	sharedRoute := "collection"
	if c.Line == Line3 {
		sharedRoute = "scollection"
	}
	var build func(col *rawCollection, parent string, isShared bool) *Node
	build = func(col *rawCollection, parent string, isShared bool) *Node {
		path := col.Label
		if parent != "" {
			path = parent + "/" + col.Label
		}
		route := "collection"
		if isShared {
			route = sharedRoute
		}
		id := col.ID
		n := &Node{ID: &id, Label: col.Label, Path: path, Shared: isShared,
			URL: fmt.Sprintf("%s/mydb/%s/%d", host, route, col.ID)}
		for _, ch := range col.Children {
			n.Children = append(n.Children, build(ch, path, isShared))
		}
		return n
	}
	rootID := root
	nodes := []*Node{{ID: &rootID, Label: AllLabel, Path: AllLabel, URL: fmt.Sprintf("%s/mydb/collection/%d", host, root)}}
	for _, col := range own {
		nodes = append(nodes, build(col, "", false))
	}
	if len(shared) > 0 {
		sn := &Node{Label: SharedLabel, Path: SharedLabel, Shared: true}
		for _, col := range shared {
			sn.Children = append(sn.Children, build(col, "", true))
		}
		nodes = append(nodes, sn)
	}
	return nodes, nil
}

// Type is one ELN element class (GET /api/v1/generic_elements/klasses.json).
type Type struct {
	Name       string
	Label      string
	Generic    bool
	URLSegment string // REST collection, e.g. /api/v1/samples
	ResultKey  string
	raw        map[string]any
	Synthetic  bool // not listed by the server, added here
}

// builtin maps the registered element types to their REST route (chemotion_api registry).
var builtin = map[string]string{
	"sample": "/api/v1/samples", "reaction": "/api/v1/reactions", "wellplate": "/api/v1/wellplates",
	"screen": "/api/v1/screens", "research_plan": "/api/v1/research_plans",
	"device_description": "/api/v1/device_descriptions", "cell_line": "/api/v1/cellline",
	"sequence_based_macromolecule_sample": "/api/v1/sequence_based_macromolecule_samples",
}

// Types lists the ELN's element classes (without the pseudo class generic_element).
func (c *Client) Types(ctx context.Context) ([]Type, error) {
	var res struct {
		Klass []map[string]any `json:"klass"`
	}
	if _, err := c.getJSON(ctx, "/api/v1/generic_elements/klasses.json", nil, &res); err != nil {
		return nil, err
	}
	var out []Type
	hasSample := false
	for _, k := range res.Klass {
		if k["name"] == "sample" {
			hasSample = true
		}
		name, _ := k["name"].(string)
		if name == "" || name == "generic_element" {
			continue
		}
		if active, ok := k["is_active"].(bool); ok && !active {
			continue
		}
		label, _ := k["label"].(string)
		if label == "" {
			label = name
		}
		generic, _ := k["is_generic"].(bool)
		t := Type{Name: name, Label: label, Generic: generic, raw: k}
		if generic {
			t.URLSegment, t.ResultKey = "/api/v1/generic_elements", "generic_element"
		} else {
			t.URLSegment, t.ResultKey = builtin[name], name
		}
		out = append(out, t)
	}
	if !hasSample {
		// ELN 4.0.2's klasses.json does not list the built-in "sample" class (4.0.1's did),
		// which makes chemotion_api's get_sample() fail with "The server has no element type".
		// The route itself works, so add the class the server omits.
		out = append([]Type{{Name: "sample", Label: "Sample", URLSegment: "/api/v1/samples", ResultKey: "sample", Synthetic: true}}, out...)
	}
	return out, nil
}

// Row is one listed element: the listing JSON, nothing parsed (like Explorer's _Row).
type Row map[string]any

// Page is one page of one type in one collection.
type Page struct {
	Items      []Row
	Total      int // X-Total, -1 if the header is missing
	TotalPages int // X-Total-Pages
	More       bool
	Page       int
}

// PageOf is ExplorerSource.page: GET <route>.json?collection_id=..&page=..&per_page=..&el_type=..
// On Line3 a shared collection is listed with sync_collection_id instead.
func (c *Client) PageOf(ctx context.Context, t Type, collectionID int64, shared bool, page, perPage int) (*Page, error) {
	if t.URLSegment == "" {
		return nil, fmt.Errorf("no REST route for type %q", t.Name)
	}
	q := url.Values{
		"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)},
		"filter_created_at": {"false"}, "product_only": {"false"}, "el_type": {t.Name},
	}
	key := "collection_id"
	if c.Line == Line3 && shared {
		key = "sync_collection_id" // v4 has no such parameter: it would list everything the caller owns
	}
	q.Set(key, strconv.FormatInt(collectionID, 10))
	var body map[string]any
	h, err := c.getJSON(ctx, t.URLSegment+".json", q, &body)
	if err != nil {
		return nil, fmt.Errorf("listing %s of collection %d: %w", t.Name, collectionID, err)
	}
	p := &Page{Total: -1, Page: page}
	if n, err := strconv.Atoi(h.Get("X-Total")); err == nil {
		p.Total = n
	}
	p.TotalPages, _ = strconv.Atoi(h.Get("X-Total-Pages"))
	rows, _ := body[t.ResultKey+"s"].([]any)
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			p.Items = append(p.Items, Row(m))
		}
	}
	if p.Total >= 0 {
		p.More = page*perPage < p.Total
	} else {
		p.More = page < p.TotalPages
	}
	return p, nil
}

// Element loads one element's detail JSON: GET <route>/<id>.json, the record
// is under the type's response key. Returns the record and the full response.
func (c *Client) Element(ctx context.Context, t Type, id int64) (record map[string]any, response map[string]any, err error) {
	if t.URLSegment == "" {
		return nil, nil, fmt.Errorf("no REST route for type %q", t.Name)
	}
	if _, err = c.getJSON(ctx, fmt.Sprintf("%s/%d.json", t.URLSegment, id), nil, &response); err != nil {
		return nil, nil, fmt.Errorf("loading %s %d: %w", t.Name, id, err)
	}
	record, _ = response[t.ResultKey].(map[string]any)
	if record == nil {
		return nil, response, fmt.Errorf("loading %s %d: answer has no %q", t.Name, id, t.ResultKey)
	}
	return record, response, nil
}

// Sample is get_sample(id).
func (c *Client) Sample(ctx context.Context, id int64) (map[string]any, error) {
	rec, _, err := c.Element(ctx, Type{Name: "sample", URLSegment: "/api/v1/samples", ResultKey: "sample"}, id)
	return rec, err
}
