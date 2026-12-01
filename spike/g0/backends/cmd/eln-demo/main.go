// eln-demo: collections tree, the first page of samples of one collection and
// the key comparison of one sample's detail JSON with a recorded fixture.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"chemassistent-spike/backends/eln"
)

func main() {
	cfgPath := flag.String("config", os.ExpandEnv("$HOME/Deveolop/KIT/chemotionapi/tests/config.json"), "chemotionapi test config")
	fixture := flag.String("fixture", "tests/fixtures/elements/sample_v401.json", "recorded sample JSON")
	flag.Parse()
	cfg, err := eln.LoadTestConfig(*cfgPath)
	must(err)
	ctx := context.Background()
	c := eln.New(cfg.URL, true)
	t0 := time.Now()
	line, version, err := c.DetectLine(ctx)
	must(err)
	fmt.Printf("ELN version %s, line %d (%.0f ms)\n", version, line, ms(t0))
	t0 = time.Now()
	method, err := c.Authenticate(ctx, cfg)
	must(err)
	fmt.Printf("login by %s (%.0f ms)\n", method, ms(t0))

	t0 = time.Now()
	nodes, err := c.Collections(ctx)
	must(err)
	fmt.Printf("collections (%.0f ms):\n", ms(t0))
	var first *eln.Node
	var print func(n *eln.Node, depth int)
	printed, total := 0, 0
	print = func(n *eln.Node, depth int) {
		total++
		if printed < 12 {
			printed++
			id := "-"
			if n.ID != nil {
				id = fmt.Sprint(*n.ID)
			}
			fmt.Printf("%s%s (id %s)\n", strings.Repeat("  ", depth+1), n.Label, id)
		}
		for _, ch := range n.Children {
			print(ch, depth+1)
		}
	}
	for _, n := range nodes {
		print(n, 0)
	}
	fmt.Printf("  ... %d collections in all\n", total)
	// A collection with samples: the first that has any, "All" otherwise.
	types, err := c.Types(ctx)
	must(err)
	var names []string
	for _, t := range types {
		names = append(names, t.Name)
	}
	fmt.Println("types:", strings.Join(names, ", "))
	var sampleType eln.Type
	for _, t := range types {
		if t.Name == "sample" {
			sampleType = t
		}
	}
	var page *eln.Page
	var walk func(ns []*eln.Node) bool
	walk = func(ns []*eln.Node) bool {
		for _, n := range ns {
			if n.ID != nil && n.Label != eln.AllLabel {
				p, err := c.PageOf(ctx, sampleType, *n.ID, n.Shared, 1, 10)
				must(err)
				if len(p.Items) > 0 {
					first, page = n, p
					return true
				}
			}
			if walk(n.Children) {
				return true
			}
		}
		return false
	}
	if !walk(nodes) {
		first = nodes[0]
		page, err = c.PageOf(ctx, sampleType, *first.ID, false, 1, 10)
		must(err)
	}
	fmt.Printf("page 1 of samples in %q: %d rows, total %d, pages %d, more=%v\n", first.Path, len(page.Items), page.Total, page.TotalPages, page.More)
	for _, r := range page.Items {
		fmt.Printf("  %v  %v  %v\n", r["id"], r["short_label"], r["name"])
	}
	if len(page.Items) == 0 {
		return
	}
	id := int64(page.Items[0]["id"].(float64))
	t0 = time.Now()
	sample, err := c.Sample(ctx, id)
	must(err)
	fmt.Printf("sample %d detail (%.0f ms): %d keys\n", id, ms(t0), len(sample))
	raw, err := os.ReadFile(*fixture)
	if err != nil {
		fmt.Println("fixture not readable:", err)
		return
	}
	var fx map[string]any
	must(json.Unmarshal(raw, &fx))
	if inner, ok := fx["sample"].(map[string]any); ok {
		fx = inner
	}
	only1, only2 := diff(sample, fx)
	fmt.Printf("top-level keys only in live: %v\ntop-level keys only in fixture: %v\n", only1, only2)
	pa, pb := map[string]bool{}, map[string]bool{}
	paths("", sample, pa)
	paths("", fx, pb)
	var la, lb []string
	for k := range pa {
		if !pb[k] {
			la = append(la, k)
		}
	}
	for k := range pb {
		if !pa[k] {
			lb = append(lb, k)
		}
	}
	sort.Strings(la)
	sort.Strings(lb)
	fmt.Printf("nested key paths: live %d, fixture %d; only in live %d, only in fixture %d\n", len(pa), len(pb), len(la), len(lb))
	fmt.Printf("  only in live (first 15): %v\n  only in fixture (first 15): %v\n", head(la), head(lb))
}

func head(s []string) []string {
	if len(s) > 15 {
		return s[:15]
	}
	return s
}

// paths collects every dict key path; arrays are entered with "[]".
func paths(prefix string, v any, out map[string]bool) {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			p := prefix + "." + k
			out[p] = true
			paths(p, x, out)
		}
	case []any:
		for _, x := range t {
			paths(prefix+"[]", x, out)
		}
	}
}

func diff(a, b map[string]any) (onlyA, onlyB []string) {
	for k := range a {
		if _, ok := b[k]; !ok {
			onlyA = append(onlyA, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			onlyB = append(onlyB, k)
		}
	}
	sort.Strings(onlyA)
	sort.Strings(onlyB)
	return
}

func ms(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
