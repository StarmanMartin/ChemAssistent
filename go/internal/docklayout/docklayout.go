// Package docklayout is the docking layout without any GUI (port of
// dock_layout.py, standard library only): which panel sits in which zone.
//
// The conversation page has four zones (left, center, right, bottom); every
// panel lives in exactly one. The layout is a small JSON-able value (also what
// the window saves in the config under "dock_layout"):
//
//	{"zones": {"left": [ids], "center": [...], "right": [...], "bottom": [...]},
//	 "current": {zone: id},      // the tab shown in a zone (optional per zone)
//	 "hidden": [zone, ...],      // zones the user hid
//	 "sizes": {"left": f, "right": f, "bottom": f}}   // fractions of the window
//
// Normalize turns anything (a saved value from an older version, a hand-edited
// or broken config) into that shape and never fails, so the window can always
// start. The sizes are fractions, the paned widgets want pixels:
// PositionsFromFractions and FractionsFromPositions convert for the three
// nested panes (outer = top | bottom zone, top = left zone | inner, inner =
// center zone | right zone). The right zone is measured against the whole
// window width, so hiding the left zone does not resize it.
package docklayout

import (
	"encoding/json"
	"math"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

// Zones in their fixed order.
var Zones = []string{"left", "center", "right", "bottom"}

// MinSize and MaxSize clamp every size.
const (
	MinSize = 0.08
	MaxSize = 0.85
)

// Sizes maps "left", "right", "bottom" to fractions.
type Sizes map[string]float64

// DefaultSizes returns a fresh copy of the default sizes.
func DefaultSizes() Sizes { return Sizes{"left": 0.22, "right": 0.32, "bottom": 0.40} }

// Layout is the normalized layout; its JSON is the config's dock_layout.
// Zones, Current, Hidden and Sizes are never nil.
type Layout struct {
	Zones   map[string][]string `json:"zones"`
	Current map[string]string   `json:"current"`
	Hidden  []string            `json:"hidden"`
	Sizes   Sizes               `json:"sizes"`
}

// Panel is a panel id with its default zone. The order of the list is the
// order missing panels are appended in.
type Panel struct {
	ID   string
	Zone string
}

func isNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case uint:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false // a bool is no size
}

func clamp(value float64) float64 { return math.Max(MinSize, math.Min(MaxSize, value)) }

func size(value any, def float64) float64 {
	f, ok := isNumber(value)
	if !ok || math.IsNaN(f) {
		return def
	}
	return clamp(f)
}

func asMap(value any) map[string]any {
	switch m := value.(type) {
	case map[string]any:
		return m
	case map[string]string: // ConfigValue's "current", handed on in Go before it is saved
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	return map[string]any{}
}

func isZone(name string) bool {
	for _, zone := range Zones {
		if zone == name {
			return true
		}
	}
	return false
}

// plain turns a Layout (or its pointer) and the config's ordered *config.Map
// (what config.ReadRawConfig gives for dock_layout) into generic JSON values;
// everything else is taken as it is.
func plain(saved any) any {
	switch saved.(type) {
	case *config.Map:
		return config.Plain(saved)
	case Layout, *Layout:
		raw, err := json.Marshal(saved)
		if err != nil {
			return nil
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return nil
		}
		return value
	}
	return saved
}

// ConfigValue is the layout as config.SaveSetting("dock_layout", …) takes it
// (config.Encode writes only its own value types, not this struct).
func (l Layout) ConfigValue() *config.Map {
	zones := config.NewMap()
	for _, zone := range Zones {
		zones.Set(zone, append([]string{}, l.Zones[zone]...))
	}
	current := map[string]string{}
	for zone, id := range l.Current {
		current[zone] = id
	}
	sizes := config.NewMap()
	for _, key := range []string{"left", "right", "bottom"} {
		if value, ok := l.Sizes[key]; ok {
			sizes.Set(key, value)
		}
	}
	return config.MapOf("zones", zones, "current", current, "hidden", append([]string{}, l.Hidden...), "sizes", sizes)
}

// Normalize returns a valid layout for `panels` from any `saved` value
// (typically the config's dock_layout: a *config.Map, or map[string]any from
// encoding/json; nil = default).
func Normalize(saved any, panels []Panel) Layout {
	known := map[string]bool{}
	var order []Panel
	for _, panel := range panels {
		zone := panel.Zone
		if !isZone(zone) {
			zone = "center"
		}
		if !known[panel.ID] {
			known[panel.ID] = true
			order = append(order, Panel{panel.ID, zone})
		}
	}
	root := asMap(plain(saved))
	savedZones := asMap(root["zones"])
	zones := map[string][]string{}
	placed := map[string]bool{}
	for _, zone := range Zones {
		zones[zone] = []string{}
		ids := asList(savedZones[zone])
		for _, item := range ids {
			if id, ok := item.(string); ok && known[id] && !placed[id] {
				zones[zone] = append(zones[zone], id)
				placed[id] = true
			}
		}
	}
	for _, panel := range order { // missing panels: end of their default zone
		if !placed[panel.ID] {
			zones[panel.Zone] = append(zones[panel.Zone], panel.ID)
		}
	}

	savedCurrent := asMap(root["current"])
	current := map[string]string{}
	for _, zone := range Zones {
		if id, ok := savedCurrent[zone].(string); ok && containsString(zones[zone], id) {
			current[zone] = id
		}
	}

	savedHidden := asList(root["hidden"])
	hidden := []string{}
	for _, zone := range Zones {
		for _, item := range savedHidden {
			if name, ok := item.(string); ok && name == zone {
				hidden = append(hidden, zone)
				break
			}
		}
	}
	allHidden := true
	for _, zone := range Zones {
		if len(zones[zone]) > 0 && !containsString(hidden, zone) {
			allHidden = false
		}
	}
	if allHidden {
		hidden = []string{} // never an invisible window
	}

	savedSizes := asMap(root["sizes"])
	sizes := Sizes{}
	for key, def := range DefaultSizes() {
		sizes[key] = size(savedSizes[key], def)
	}
	return Layout{Zones: zones, Current: current, Hidden: hidden, Sizes: sizes}
}

// Default is the layout with every panel in its default zone.
func Default(panels []Panel) Layout { return Normalize(nil, panels) }

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// Positions are the pixel positions of the three paned widgets.
type Positions struct {
	Outer, Top, Inner int
}

func (s Sizes) get(key string) float64 {
	value, ok := s[key]
	if !ok {
		return DefaultSizes()[key]
	}
	return size(value, DefaultSizes()[key])
}

// PositionsFromFractions are the pixel positions of the paned widgets for the
// zone sizes (Python's round: halves go to the even number).
func PositionsFromFractions(sizes Sizes, width, height float64) Positions {
	left, right, bottom := sizes.get("left"), sizes.get("right"), sizes.get("bottom")
	top := width * left
	return Positions{
		Outer: int(math.RoundToEven(height * (1 - bottom))),
		Top:   int(math.RoundToEven(top)),
		Inner: int(math.RoundToEven((width - top) - width*right)),
	}
}

// FractionsFromPositions is the inverse of PositionsFromFractions, clamped to
// MinSize..MaxSize; without a real size it gives the defaults.
func FractionsFromPositions(positions Positions, width, height float64) Sizes {
	if width <= 0 || height <= 0 {
		return DefaultSizes()
	}
	top := float64(positions.Top)
	return Sizes{
		"left":   clamp(top / width),
		"right":  clamp((width - top - float64(positions.Inner)) / width),
		"bottom": clamp(1 - float64(positions.Outer)/height),
	}
}

// MeasurableSizes are the `sizes` keys that live pane positions can tell, from
// which zones are shown. A size is only a position of a handle when both
// sides of that pane are on screen: bottom needs the top part (any of
// left/center/right) and the bottom zone, left needs the left zone and one of
// center/right, right needs both center and right. The others keep their
// saved value.
func MeasurableSizes(shown map[string]bool) map[string]bool {
	left, center, right, bottom := shown["left"], shown["center"], shown["right"], shown["bottom"]
	inner := center || right
	keys := map[string]bool{}
	if (left || inner) && bottom {
		keys["bottom"] = true
	}
	if left && inner {
		keys["left"] = true
	}
	if center && right {
		keys["right"] = true
	}
	return keys
}

// asList is a saved list as []any, whether it was read from JSON ([]any) or built in Go ([]string, as
// the dock's own layout() returns before it is saved).
func asList(v any) []any {
	switch list := v.(type) {
	case []any:
		return list
	case []string:
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = item
		}
		return out
	}
	return nil
}
