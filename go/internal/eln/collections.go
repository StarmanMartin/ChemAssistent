package eln

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Node is a collection tree node as the Explorer shows it. ID and URL are
// nil/"" for "Shared with me".
type Node struct {
	ID       *int64  `json:"id"`
	Label    string  `json:"label"`
	Path     string  `json:"path"`
	Shared   bool    `json:"shared"`
	URL      string  `json:"url"` // "" = None
	Children []*Node `json:"children"`
}

// Collection names a collection for a listing (Python passes a dict with id and shared).
type Collection struct {
	ID     *int64
	Shared bool
}

// Ref is the node as a listing's collection.
func (n *Node) Ref() Collection { return Collection{ID: n.ID, Shared: n.Shared} }

// CollectionKey is explorer_view.collection_key: own and shared collections may
// share ids (v312: separate tables).
type CollectionKey struct {
	Shared bool
	ID     int64 // 0 for "Shared with me"
	HasID  bool
}

// KeyOf is the node's key.
func KeyOf(n *Node) CollectionKey {
	k := CollectionKey{Shared: n.Shared}
	if n.ID != nil {
		k.ID, k.HasID = *n.ID, true
	}
	return k
}

// rawCollection is one entry of /api/v1/collections/ (4.x, flat), roots.json
// or sync_remote_roots (3.x, nested).
type rawCollection struct {
	ID       int64            `json:"id"`
	Label    any              `json:"label"`
	Ancestry string           `json:"ancestry"`
	Position *float64         `json:"position"`
	Children []*rawCollection `json:"children"`
}

func (c *rawCollection) label() string {
	if s, ok := c.Label.(string); ok {
		return s
	}
	if c.Label == nil {
		return ""
	}
	return fmt.Sprint(c.Label)
}

func ancestors(a string) []int64 {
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

// cyclic is utils.break_parent_cycles: the nodes on a cycle of parent links
// (only the cycle, not the nodes leading into one).
func cyclic(parentOf map[int64]*int64, order []int64) map[int64]bool {
	cycle := map[int64]bool{}
	settled := map[int64]bool{}
	for _, start := range order {
		if settled[start] || cycle[start] {
			continue
		}
		var chain []int64
		seen := map[int64]bool{}
		node := &start
		for node != nil && !seen[*node] {
			if _, ok := parentOf[*node]; !ok {
				break
			}
			seen[*node] = true
			chain = append(chain, *node)
			node = parentOf[*node]
		}
		if node != nil && seen[*node] {
			for i, id := range chain {
				if id == *node {
					for _, c := range chain[i:] {
						cycle[c] = true
					}
					break
				}
			}
		} else {
			for _, id := range chain {
				settled[id] = true
			}
		}
	}
	return cycle
}

// nestByAncestry is collection.nest_by_ancestry: it rebuilds a nested tree from
// ELN 4's flat list. An entry attaches to its nearest ancestor present in the
// list; one with none is top level; entries on an ancestry cycle become top level.
func nestByAncestry(flat []*rawCollection) []*rawCollection {
	nodes := map[int64]*rawCollection{}
	for _, c := range flat {
		copied := *c
		copied.Children = nil
		nodes[c.ID] = &copied
	}
	sorted := append([]*rawCollection(nil), flat...)
	position := func(c *rawCollection) float64 {
		if c.Position == nil {
			return 0
		}
		return *c.Position
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		da, db := len(ancestors(a.Ancestry)), len(ancestors(b.Ancestry))
		if da != db {
			return da < db
		}
		if position(a) != position(b) {
			return position(a) < position(b)
		}
		return a.ID < b.ID
	})
	parentOf := map[int64]*int64{}
	var order []int64
	for _, c := range flat {
		var parent *int64
		ids := ancestors(c.Ancestry)
		for i := len(ids) - 1; i >= 0; i-- {
			if _, ok := nodes[ids[i]]; ok && ids[i] != c.ID {
				id := ids[i]
				parent = &id
				break
			}
		}
		parentOf[c.ID] = parent
		order = append(order, c.ID)
	}
	loops := cyclic(parentOf, order)
	var roots []*rawCollection
	for _, c := range sorted {
		node := nodes[c.ID]
		if p := parentOf[c.ID]; p == nil || loops[c.ID] {
			roots = append(roots, node)
		} else {
			nodes[*p].Children = append(nodes[*p].Children, node)
		}
	}
	return roots
}

// Collections is ExplorerSource.collections() on one logged-in client: "All"
// (the root's id), the own tree, then "Shared with me" (only when something is
// shared).
//
//	ELN 4.x: GET /api/v1/collections/ ({own[], shared_with_me[]}, flat) and /api/v1/collections/all
//	ELN 3.x: GET /api/v1/collections/roots.json, /api/v1/syncCollections/sync_remote_roots and /api/v1/collections/all
func (c *Client) Collections(ctx context.Context) ([]*Node, error) {
	var own, shared []*rawCollection
	var all struct {
		Collection *rawCollection `json:"collection"`
	}
	if c.Line == Line3 {
		var roots struct {
			Collections []*rawCollection `json:"collections"`
		}
		if err := c.collectionsGet(ctx, "/api/v1/collections/roots.json", &roots); err != nil {
			return nil, err
		}
		own = roots.Collections
	} else {
		var listing struct {
			Own          []*rawCollection `json:"own"`
			SharedWithMe []*rawCollection `json:"shared_with_me"`
		}
		if err := c.collectionsGet(ctx, "/api/v1/collections/", &listing); err != nil {
			return nil, err
		}
		own, shared = listing.Own, listing.SharedWithMe
	}
	if err := c.collectionsGet(ctx, "/api/v1/collections/all", &all); err != nil {
		return nil, err
	}
	if all.Collection == nil {
		return nil, errf("This account has no 'All' collection, so its collection tree cannot be loaded. " +
			"That normally means the account has never owned or been shared an element.")
	}
	root := all.Collection.ID
	if c.Line == Line3 {
		var sync struct {
			SyncCollections []*rawCollection `json:"syncCollections"`
		}
		if err := c.collectionsGet(ctx, "/api/v1/syncCollections/sync_remote_roots", &sync); err != nil {
			return nil, err
		}
		shared = sync.SyncCollections
	} else {
		// 'All' is exposed as the root itself: not also one of its own children.
		var owned []*rawCollection
		for _, col := range own {
			if col.ID != root {
				owned = append(owned, col)
			}
		}
		own, shared = nestByAncestry(owned), nestByAncestry(shared)
	}

	host := c.base
	sharedRoute := "collection"
	if c.Line == Line3 {
		sharedRoute = "scollection" // the web client's route for synced collections
	}
	var build func(col *rawCollection, parent string, isShared bool) *Node
	build = func(col *rawCollection, parent string, isShared bool) *Node {
		label := col.label()
		path := label
		if parent != "" {
			path = parent + "/" + label
		}
		route := "collection"
		if isShared {
			route = sharedRoute
		}
		id := col.ID
		node := &Node{ID: &id, Label: label, Path: path, Shared: isShared,
			URL: fmt.Sprintf("%s/mydb/%s/%d", host, route, col.ID), Children: []*Node{}}
		for _, child := range col.Children {
			node.Children = append(node.Children, build(child, path, isShared))
		}
		return node
	}
	rootID := root
	nodes := []*Node{{ID: &rootID, Label: AllLabel, Path: AllLabel,
		URL: fmt.Sprintf("%s/mydb/collection/%d", host, root), Children: []*Node{}}}
	for _, col := range own {
		nodes = append(nodes, build(col, "", false))
	}
	if len(shared) > 0 {
		node := &Node{Label: SharedLabel, Path: SharedLabel, Shared: true, Children: []*Node{}}
		for _, col := range shared {
			node.Children = append(node.Children, build(col, "", true))
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

// collectionsGet is chemotion_api's collection loading: a failure is
// ConnectionError(f'{status} -> {text}'), without the request in it.
func (c *Client) collectionsGet(ctx context.Context, path string, out any) error {
	_, err := c.getJSON(ctx, path, nil, "", out)
	if h, ok := err.(*HTTPError); ok && h.Status != 401 {
		return &ConnectError{fmt.Sprintf("%d -> %s", h.Status, h.Snippet)}
	}
	return err
}
