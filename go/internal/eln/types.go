package eln

import (
	"context"
	"sort"
	"strings"
)

// PseudoTypes are chemotion_api's pseudo classes: "any generic element", not a type of its own.
var PseudoTypes = map[string]bool{"generic_element": true}

// builtinRoute is the REST route and response key of a built-in element type
// (chemotion_api's registry, per ELN line).
type builtinRoute struct {
	URL string
	Key string
	// Line3 is false for types ELN 3.1 does not have (no view there).
	Line3 bool
	// Bare: the detail answer is the record itself, not wrapped under Key (cell lines).
	Bare bool
}

var builtins = map[string]builtinRoute{
	"sample":                              {URL: "/api/v1/samples", Key: "sample", Line3: true},
	"reaction":                            {URL: "/api/v1/reactions", Key: "reaction", Line3: true},
	"wellplate":                           {URL: "/api/v1/wellplates", Key: "wellplate", Line3: true},
	"screen":                              {URL: "/api/v1/screens", Key: "screen", Line3: true},
	"research_plan":                       {URL: "/api/v1/research_plans", Key: "research_plan", Line3: true},
	"cell_line":                           {URL: "/api/v1/cell_lines", Key: "cell_line", Bare: true},
	"device_description":                  {URL: "/api/v1/device_descriptions", Key: "device_description"},
	"sequence_based_macromolecule_sample": {URL: "/api/v1/sequence_based_macromolecule_samples", Key: "sequence_based_macromolecule_sample"},
}

// IsBuiltin reports whether name is a built-in element type.
func IsBuiltin(name string) bool { _, ok := builtins[name]; return ok }

// genericRoute is where LabIMotion elements live; a detail answer sits under
// "element", a listing under "generic_elements".
const (
	genericURL     = "/api/v1/generic_elements"
	genericKey     = "element"
	genericListKey = "generic_element"
)

// Class is one element class of the server (an entry of klasses.json).
type Class map[string]any

func (k Class) str(key string) string {
	if s, ok := k[key].(string); ok {
		return s
	}
	return ""
}

func (k Class) bool(key string) (value, present bool) {
	v, ok := k[key].(bool)
	return v, ok
}

// Generic reports is_generic.
func (k Class) Generic() bool { v, _ := k.bool("is_generic"); return v }

// Label is the label, else the name.
func (k Class) Label() string {
	if l := k.str("label"); l != "" {
		return l
	}
	return k.str("name")
}

// syntheticSample is the class ELN 4.0.2's klasses.json does not list although
// the route works (Chemotion/ChemotionAPI#71): without it nothing could be
// listed or opened for samples.
func syntheticSample() Class {
	return Class{"name": "sample", "label": "Sample", "is_generic": false, "is_active": true, "place": float64(1)}
}

// loadClasses is ElementManager.get_all_classes: klasses.json by name (in the
// server's order) plus the pseudo class generic_element.
func (c *Client) loadClasses(ctx context.Context) (map[string]Class, []string, error) {
	var res struct {
		Klass []Class `json:"klass"`
	}
	if _, err := c.getJSON(ctx, "/api/v1/generic_elements/klasses.json", nil, "", &res); err != nil {
		if h, ok := err.(*HTTPError); ok && h.Status != 401 {
			return nil, nil, &ConnectError{"Counld not get the genetic elements"}
		}
		return nil, nil, err
	}
	classes := map[string]Class{}
	var names []string
	for _, k := range res.Klass {
		name := k.str("name")
		if name == "" {
			continue
		}
		if _, dup := classes[name]; !dup {
			names = append(names, name)
		}
		classes[name] = k
	}
	if _, ok := classes["sample"]; !ok {
		classes["sample"] = syntheticSample()
		names = append([]string{"sample"}, names...)
	}
	return classes, names, nil
}

// TypeInfo is one entry of the Explorer's type list.
type TypeInfo struct {
	Name    string `json:"name"`
	Label   string `json:"label"`
	Generic bool   `json:"generic"`
	Shown   bool   `json:"shown"`
}

// typeList is ExplorerSource.types(): the ELN's types in its order ("place"),
// then the generic ones by label; inactive ones and the pseudo class left
// out. `shown`: chosen in the config (explorer_types), else DefaultTypes.
func typeList(classes map[string]Class, names []string, chosen []string) []TypeInfo {
	type entry struct {
		generic bool
		place   float64
		label   string
		name    string
		class   Class
	}
	var found []entry
	for _, name := range names {
		k := classes[name]
		if PseudoTypes[name] {
			continue
		}
		if active, ok := k.bool("is_active"); ok && !active {
			continue
		}
		place := 1000.0
		if p, ok := k["place"].(float64); ok {
			place = p
		}
		label := k.str("label")
		if label == "" {
			label = name
		}
		found = append(found, entry{k.Generic(), place, strings.ToLower(label), name, k})
	}
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.generic != b.generic {
			return !a.generic
		}
		if a.place != b.place {
			return a.place < b.place
		}
		return a.label < b.label
	})
	shown := DefaultTypes
	if chosen != nil {
		shown = chosen
	}
	out := make([]TypeInfo, 0, len(found))
	for _, e := range found {
		on := false
		for _, s := range shown {
			on = on || s == e.name
		}
		out = append(out, TypeInfo{Name: e.name, Label: e.class.Label(), Generic: e.generic, Shown: on})
	}
	return out
}

// typeLabel is explorer.type_label: the class label, else the name for people.
func typeLabel(name string, classes map[string]Class) string {
	if k, ok := classes[name]; ok {
		if l := k.str("label"); l != "" {
			return l
		}
	}
	text := strings.ReplaceAll(name, "_", " ")
	if text == "" {
		return ""
	}
	r := []rune(text)
	return strings.ToUpper(string(r[:1])) + strings.ToLower(string(r[1:]))
}

// listRoute is where a type's listing is, and under which key (plus "s") the
// answer lists its elements. A generic type uses /generic_elements.
func listRoute(k Class) (url, key string, ok bool) {
	if k.Generic() {
		return genericURL, genericListKey, true
	}
	if b, ok := builtins[k.str("name")]; ok {
		return b.URL, b.Key, true
	}
	return "", "", false
}
