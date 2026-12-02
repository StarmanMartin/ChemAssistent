package docklayout

import (
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

var panels = []Panel{{"conversation", "bottom"}, {"results", "right"}, {"explorer", "left"}, {"details", "center"}}

// zones builds a zones map with every zone present.
func zones(kw map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, zone := range Zones {
		out[zone] = []string{}
	}
	for k, v := range kw {
		out[k] = v
	}
	return out
}

func list(items ...any) []any { return items }

// jsonValue decodes JSON text the way the config does.
func jsonValue(t *testing.T, text string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestDefaultLayoutShape(t *testing.T) {
	layout := Default(panels)
	want := Layout{
		Zones:   map[string][]string{"left": {"explorer"}, "center": {"details"}, "right": {"results"}, "bottom": {"conversation"}},
		Current: map[string]string{}, Hidden: []string{}, Sizes: Sizes{"left": 0.22, "right": 0.32, "bottom": 0.40}}
	if !reflect.DeepEqual(layout, want) {
		t.Errorf("%+v", layout)
	}
	if !reflect.DeepEqual(Normalize(nil, panels), layout) {
		t.Error("nil differs")
	}
	raw, _ := json.Marshal(layout)
	if string(raw) != `{"zones":{"bottom":["conversation"],"center":["details"],"left":["explorer"],"right":["results"]},"current":{},"hidden":[],"sizes":{"bottom":0.4,"left":0.22,"right":0.32}}` {
		t.Errorf("json: %s", raw)
	}
}

func TestGarbageGivesDefault(t *testing.T) {
	for _, garbage := range []any{nil, "x", 5, 1.5, true, []any{}, []any{"zones"}, map[string]any{},
		map[string]any{"zones": 3.0}, map[string]any{"zones": []any{}},
		map[string]any{"zones": map[string]any{"left": "explorer"}},
		map[string]any{"zones": map[string]any{"left": list(nil, 3.0, []any{}, map[string]any{})}},
		[]byte("zones"), struct{}{}} {
		if !reflect.DeepEqual(Normalize(garbage, panels), Default(panels)) {
			t.Errorf("%#v", garbage)
		}
	}
}

func TestGarbageFieldsInsideADict(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list(list("a"), map[string]any{"a": 1.0}, 7.0)},
		"current": list("x"), "hidden": "left", "sizes": list(1.0, 2.0)}
	if !reflect.DeepEqual(Normalize(saved, panels), Default(panels)) {
		t.Error("not the default")
	}
}

func TestSavedPlacementIsKeptAndMissingPanelsAppended(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"right": list("explorer", "results"), "left": list("details")}}
	got := Normalize(saved, panels).Zones
	want := zones(map[string][]string{"left": {"details"}, "right": {"explorer", "results"}, "bottom": {"conversation"}})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestMissingPanelGoesToTheEndOfItsDefaultZone(t *testing.T) {
	got := Normalize(map[string]any{"zones": map[string]any{"right": list("explorer")}}, panels).Zones
	if !reflect.DeepEqual(got["right"], []string{"explorer", "results"}) || len(got["left"]) != 0 || !reflect.DeepEqual(got["center"], []string{"details"}) {
		t.Errorf("%v", got)
	}
}

func TestDuplicatesFirstValidPlaceWins(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list("results", "results"), "center": list("results", "explorer"), "right": list("explorer")}}
	got := Normalize(saved, panels).Zones
	if !reflect.DeepEqual(got["left"], []string{"results"}) || !reflect.DeepEqual(got["center"], []string{"explorer", "details"}) || len(got["right"]) != 0 {
		t.Errorf("%v", got)
	}
	total := 0
	for _, ids := range got {
		total += len(ids)
	}
	if total != 4 {
		t.Error(total)
	}
}

func TestUnknownIDsAndZonesDropped(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list("nope", "explorer"), "top": list("details"), "": list("results")},
		"current": map[string]any{"top": "details"}, "hidden": list("top", "left")}
	got := Normalize(saved, panels)
	want := zones(map[string][]string{"left": {"explorer"}, "center": {"details"}, "right": {"results"}, "bottom": {"conversation"}})
	if !reflect.DeepEqual(got.Zones, want) || len(got.Current) != 0 || !reflect.DeepEqual(got.Hidden, []string{"left"}) {
		t.Errorf("%+v", got)
	}
}

func TestCurrentValidated(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list("explorer", "details")},
		"current": map[string]any{"left": "details", "center": "details", "right": "nope", "bottom": 5.0, "top": "x"}}
	if got := Normalize(saved, panels).Current; !reflect.DeepEqual(got, map[string]string{"left": "details"}) {
		t.Errorf("%v", got)
	}
}

func TestHiddenOrderDuplicatesAndTypes(t *testing.T) {
	saved := map[string]any{"hidden": list("bottom", "left", "left", 3.0, nil, list("x"))}
	if got := Normalize(saved, panels).Hidden; !reflect.DeepEqual(got, []string{"left", "bottom"}) {
		t.Errorf("%v", got)
	}
}

func TestAllHiddenIsEmptied(t *testing.T) {
	saved := map[string]any{"hidden": list("left", "center", "right", "bottom")}
	if got := Normalize(saved, panels).Hidden; len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestAllZonesWithPanelsHiddenIsEmptiedButEmptyZoneMayStayHidden(t *testing.T) {
	onlyTwo := []Panel{{"explorer", "left"}, {"details", "center"}}
	if got := Normalize(map[string]any{"hidden": list("left", "center")}, onlyTwo).Hidden; len(got) != 0 {
		t.Errorf("%v", got)
	}
	if got := Normalize(map[string]any{"hidden": list("left", "right")}, onlyTwo).Hidden; !reflect.DeepEqual(got, []string{"left", "right"}) {
		t.Errorf("%v", got)
	}
}

func TestNoPanels(t *testing.T) {
	layout := Normalize(map[string]any{"hidden": list("left")}, nil)
	if !reflect.DeepEqual(layout.Zones, zones(nil)) || len(layout.Hidden) != 0 {
		t.Errorf("%+v", layout)
	}
}

func TestSizesClampedAndDefaults(t *testing.T) {
	saved := map[string]any{"sizes": map[string]any{"left": 0.01, "right": 5.0, "bottom": 0.5, "extra": 0.3}}
	want := Sizes{"left": MinSize, "right": MaxSize, "bottom": 0.5}
	if got := Normalize(saved, panels).Sizes; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestBadSizesUseDefault(t *testing.T) {
	for _, bad := range []any{true, false, "0.5", nil, list(0.5), map[string]any{}, math.NaN()} {
		saved := map[string]any{"sizes": map[string]any{"left": bad, "right": bad, "bottom": bad}}
		if got := Normalize(saved, panels).Sizes; !reflect.DeepEqual(got, DefaultSizes()) {
			t.Errorf("%#v: %v", bad, got)
		}
	}
}

func TestInfiniteAndIntSizes(t *testing.T) {
	saved := map[string]any{"sizes": map[string]any{"left": math.Inf(1), "right": math.Inf(-1), "bottom": 0}}
	want := Sizes{"left": MaxSize, "right": MinSize, "bottom": MinSize}
	if got := Normalize(saved, panels).Sizes; !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
}

func TestOutputIsNewAndIdempotent(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list("explorer")}, "hidden": list("bottom")}
	once := Normalize(saved, panels)
	if !reflect.DeepEqual(Normalize(once, panels), once) || !reflect.DeepEqual(Normalize(&once, panels), once) {
		t.Error("not idempotent")
	}
	once.Zones["left"] = append(once.Zones["left"], "x")
	if got := saved["zones"].(map[string]any)["left"].([]any); len(got) != 1 {
		t.Error("input changed")
	}
	if got := Default(panels).Zones["left"]; !reflect.DeepEqual(got, []string{"explorer"}) {
		t.Error("default changed")
	}
	// What the config stores comes back unchanged through JSON.
	raw, _ := json.Marshal(once)
	if got := Normalize(jsonValue(t, string(raw)), panels); !reflect.DeepEqual(got, Normalize(once, panels)) {
		t.Errorf("%+v", got)
	}
}

func TestDefaultZoneUnknownFallsBackToCenter(t *testing.T) {
	layout := Normalize(nil, []Panel{{"a", "nowhere"}, {"b", "left"}})
	if !reflect.DeepEqual(layout.Zones["center"], []string{"a"}) || !reflect.DeepEqual(layout.Zones["left"], []string{"b"}) {
		t.Errorf("%v", layout.Zones)
	}
}

func TestPositionsFromFractions(t *testing.T) {
	got := PositionsFromFractions(Sizes{"left": 0.2, "right": 0.3, "bottom": 0.4}, 1000, 800)
	if got != (Positions{Outer: 480, Top: 200, Inner: 500}) {
		t.Errorf("%+v", got)
	}
}

func TestPositionsUseDefaultsForMissingAndClamp(t *testing.T) {
	if got := PositionsFromFractions(Sizes{}, 1000, 1000); got != (Positions{Outer: 600, Top: 220, Inner: 460}) {
		t.Errorf("%+v", got)
	}
	got := PositionsFromFractions(Sizes{"left": 0.0, "right": 9, "bottom": 9}, 1000, 1000)
	if got.Top != 80 || got.Outer != 150 {
		t.Errorf("%+v", got)
	}
	// Python's round(): halves go to the even number.
	if got := PositionsFromFractions(Sizes{"left": 0.25, "right": 0.25, "bottom": 0.25}, 10, 10); got.Top != 2 || got.Outer != 8 {
		t.Errorf("%+v", got)
	}
}

func near(a, b Sizes, tol float64) bool {
	for k := range b {
		if math.Abs(a[k]-b[k]) > tol {
			return false
		}
	}
	return len(a) == len(b)
}

func TestFractionsFromPositions(t *testing.T) {
	got := FractionsFromPositions(Positions{Outer: 480, Top: 200, Inner: 500}, 1000, 800)
	if !near(got, Sizes{"left": 0.2, "right": 0.3, "bottom": 0.4}, 1e-9) {
		t.Errorf("%v", got)
	}
}

func TestFractionsClampedAndDegenerate(t *testing.T) {
	got := FractionsFromPositions(Positions{Outer: 0, Top: 0, Inner: 5000}, 1000, 1000)
	if !reflect.DeepEqual(got, Sizes{"left": MinSize, "right": MinSize, "bottom": MaxSize}) {
		t.Errorf("%v", got)
	}
	if got := FractionsFromPositions(Positions{Outer: 1, Top: 1, Inner: 1}, 0, 0); !reflect.DeepEqual(got, DefaultSizes()) {
		t.Errorf("%v", got)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, size := range [][2]float64{{1920, 1080}, {1366, 768}, {777, 555}} {
		for _, sizes := range []Sizes{DefaultSizes(), {"left": 0.1, "right": 0.5, "bottom": 0.25}, {"left": 0.5, "right": 0.1, "bottom": 0.7}} {
			back := FractionsFromPositions(PositionsFromFractions(sizes, size[0], size[1]), size[0], size[1])
			if !near(back, sizes, 1.0/math.Min(size[0], size[1])) {
				t.Errorf("%v %v -> %v", size, sizes, back)
			}
		}
	}
}

func TestMeasurableSizes(t *testing.T) {
	cases := []struct {
		zones    []string
		expected []string
	}{
		{[]string{"left", "center", "right", "bottom"}, []string{"bottom", "left", "right"}},
		{[]string{"center", "right", "bottom"}, []string{"bottom", "right"}},
		{[]string{"left", "center", "bottom"}, []string{"bottom", "left"}},
		{[]string{"left", "bottom"}, []string{"bottom"}},
		{[]string{"left", "right"}, []string{"left"}},
		{[]string{"center", "right"}, []string{"right"}},
		{[]string{"bottom"}, nil},
		{[]string{"left"}, nil},
		{nil, nil},
	}
	for _, c := range cases {
		shown := map[string]bool{}
		for _, zone := range c.zones {
			shown[zone] = true
		}
		var got []string
		for key := range MeasurableSizes(shown) {
			got = append(got, key)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, c.expected) {
			t.Errorf("%v: %v, want %v", c.zones, got, c.expected)
		}
	}
}

// The layout goes through config.json: config.Encode writes it, the config's
// parser gives a *config.Map back, and Normalize reads that.
func TestLayoutThroughConfigFile(t *testing.T) {
	layout := Normalize(map[string]any{"zones": map[string]any{"left": list("results")},
		"hidden": list("right"), "sizes": map[string]any{"left": 0.3}}, panels)
	raw, err := config.Encode(config.MapOf("dock_layout", layout.ConfigValue()), true)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := config.ParseMap(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := Normalize(parsed.Value("dock_layout"), panels); !reflect.DeepEqual(got, layout) {
		t.Errorf("%+v != %+v", got, layout)
	}
}

// A layout built in Go ([]string lists, as the dock hands it on before it is saved) normalizes like
// one read from JSON ([]any lists).
func TestNormalizeTakesStringLists(t *testing.T) {
	saved := map[string]any{
		"zones":  map[string]any{"left": []string{"details", "explorer"}},
		"hidden": []string{"right"},
	}
	got := Normalize(saved, panels)
	if z := got.Zones["left"]; len(z) != 2 || z[0] != "details" || z[1] != "explorer" {
		t.Errorf("zones %v", got.Zones)
	}
	if len(got.Hidden) != 1 || got.Hidden[0] != "right" {
		t.Errorf("hidden %v", got.Hidden)
	}
	// ConfigValue (what the dock's saver hands the next window) keeps the shown tab per zone.
	saved["current"] = map[string]any{"left": "explorer"}
	again := Normalize(Normalize(saved, panels).ConfigValue(), panels)
	if again.Current["left"] != "explorer" {
		t.Errorf("current %v", again.Current)
	}
}
