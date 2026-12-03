package docklayout

import (
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/config"
)

var panels = []Panel{{"conversation", "bottom"}, {"explorer", "left"}, {"details", "center"}}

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
		Zones:   zones(map[string][]string{"left": {"explorer"}, "center": {"details"}, "bottom": {"conversation"}}),
		Current: map[string]string{}, Hidden: []string{}, Sizes: Sizes{"left": 0.25, "bottom": 0.40}}
	if !reflect.DeepEqual(layout, want) {
		t.Errorf("%+v", layout)
	}
	raw, _ := json.Marshal(layout)
	if string(raw) != `{"zones":{"bottom":["conversation"],"center":["details"],"left":["explorer"]},"current":{},"hidden":[],"sizes":{"bottom":0.4,"left":0.25}}` {
		t.Errorf("%s", raw)
	}
}

// A layout saved before G10 (a right zone with the Results panel, a right size) is read without them:
// the panels that remain keep their places.
func TestOlderLayoutWithRightZoneAndResults(t *testing.T) {
	saved := jsonValue(t, `{"zones": {"left": ["explorer"], "center": ["details"], "right": ["results"], "bottom": ["conversation"]},
		"current": {"right": "results", "left": "explorer"}, "hidden": ["right"], "sizes": {"left": 0.3, "right": 0.32, "bottom": 0.5}}`)
	got := Normalize(saved, panels)
	want := Layout{
		Zones:   zones(map[string][]string{"left": {"explorer"}, "center": {"details"}, "bottom": {"conversation"}}),
		Current: map[string]string{"left": "explorer"}, Hidden: []string{}, Sizes: Sizes{"left": 0.3, "bottom": 0.5}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

// A panel that sat in the removed right zone returns to its default zone.
func TestPanelFromRightZoneReturnsToDefault(t *testing.T) {
	got := Normalize(map[string]any{"zones": map[string]any{"right": list("explorer", "results"), "left": list("details")}}, panels)
	if !reflect.DeepEqual(got.Zones["left"], []string{"details", "explorer"}) || len(got.Zones["center"]) != 0 {
		t.Errorf("%v", got.Zones)
	}
}

func TestMovedPanelsStayAndDuplicatesGoAway(t *testing.T) {
	saved := map[string]any{"zones": map[string]any{"left": list("details", "details"), "center": list("details", "explorer"), "bottom": list("explorer")}}
	got := Normalize(saved, panels).Zones
	if !reflect.DeepEqual(got["left"], []string{"details"}) || !reflect.DeepEqual(got["center"], []string{"explorer"}) ||
		!reflect.DeepEqual(got["bottom"], []string{"conversation"}) {
		t.Errorf("%v", got)
	}
}

func TestBrokenInputNeverFails(t *testing.T) {
	for _, bad := range []any{nil, 5, "x", []any{1}, map[string]any{"zones": 3, "current": "x", "hidden": 7, "sizes": []any{}}} {
		got := Normalize(bad, panels)
		if !reflect.DeepEqual(got, Default(panels)) {
			t.Errorf("%v: %+v", bad, got)
		}
	}
}

func TestCurrentMustBeInItsZone(t *testing.T) {
	saved := map[string]any{"current": map[string]any{"left": "details", "center": "details", "bottom": 5.0, "top": "x"}}
	got := Normalize(saved, panels).Current
	if !reflect.DeepEqual(got, map[string]string{"center": "details"}) {
		t.Errorf("%v", got)
	}
}

func TestAllHiddenShowsEverything(t *testing.T) {
	if got := Normalize(map[string]any{"hidden": list("left", "center", "bottom")}, panels).Hidden; len(got) != 0 {
		t.Errorf("%v", got)
	}
	onlyTwo := []Panel{{"a", "left"}, {"b", "bottom"}}
	if got := Normalize(map[string]any{"hidden": list("left", "right")}, onlyTwo).Hidden; !reflect.DeepEqual(got, []string{"left"}) {
		t.Errorf("%v", got)
	}
}

func TestSizesClampedAndBadValuesDefault(t *testing.T) {
	got := Normalize(map[string]any{"sizes": map[string]any{"left": 0.01, "bottom": 5.0, "extra": 0.3}}, panels).Sizes
	if !reflect.DeepEqual(got, Sizes{"left": MinSize, "bottom": MaxSize}) {
		t.Errorf("%v", got)
	}
	for _, bad := range []any{"x", true, nil, math.NaN()} {
		got := Normalize(map[string]any{"sizes": map[string]any{"left": bad, "bottom": bad}}, panels).Sizes
		if !reflect.DeepEqual(got, DefaultSizes()) {
			t.Errorf("%v: %v", bad, got)
		}
	}
	got = Normalize(map[string]any{"sizes": map[string]any{"left": math.Inf(1), "bottom": 0}}, panels).Sizes
	if !reflect.DeepEqual(got, Sizes{"left": MaxSize, "bottom": MinSize}) {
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
	raw, _ := json.Marshal(once)
	if got := Normalize(jsonValue(t, string(raw)), panels); !reflect.DeepEqual(got, Normalize(once, panels)) {
		t.Errorf("%+v", got)
	}
}

func TestDefaultZoneUnknownFallsBackToCenter(t *testing.T) {
	layout := Normalize(nil, []Panel{{"a", "nowhere"}, {"b", "left"}, {"c", "right"}})
	if !reflect.DeepEqual(layout.Zones["center"], []string{"a", "c"}) || !reflect.DeepEqual(layout.Zones["left"], []string{"b"}) {
		t.Errorf("%v", layout.Zones)
	}
}

func TestPositionsFromFractions(t *testing.T) {
	got := PositionsFromFractions(Sizes{"left": 0.2, "bottom": 0.4}, 1000, 800)
	if got != (Positions{Outer: 480, Top: 200}) {
		t.Errorf("%+v", got)
	}
}

func TestPositionsUseDefaultsForMissingAndClamp(t *testing.T) {
	if got := PositionsFromFractions(Sizes{}, 1000, 1000); got != (Positions{Outer: 600, Top: 250}) {
		t.Errorf("%+v", got)
	}
	got := PositionsFromFractions(Sizes{"left": 0.0, "bottom": 9}, 1000, 1000)
	if got.Top != 80 || got.Outer != 150 {
		t.Errorf("%+v", got)
	}
	// Python's round(): halves go to the even number.
	if got := PositionsFromFractions(Sizes{"left": 0.25, "bottom": 0.25}, 10, 10); got.Top != 2 || got.Outer != 8 {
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
	got := FractionsFromPositions(Positions{Outer: 480, Top: 200}, 1000, 800)
	if !near(got, Sizes{"left": 0.2, "bottom": 0.4}, 1e-9) {
		t.Errorf("%v", got)
	}
}

func TestFractionsClampedAndDegenerate(t *testing.T) {
	got := FractionsFromPositions(Positions{Outer: 0, Top: 0}, 1000, 1000)
	if !reflect.DeepEqual(got, Sizes{"left": MinSize, "bottom": MaxSize}) {
		t.Errorf("%v", got)
	}
	if got := FractionsFromPositions(Positions{Outer: 1, Top: 1}, 0, 0); !reflect.DeepEqual(got, DefaultSizes()) {
		t.Errorf("%v", got)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, size := range [][2]float64{{1920, 1080}, {1366, 768}, {777, 555}} {
		for _, sizes := range []Sizes{DefaultSizes(), {"left": 0.1, "bottom": 0.25}, {"left": 0.5, "bottom": 0.7}} {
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
		{[]string{"left", "center", "bottom"}, []string{"bottom", "left"}},
		{[]string{"center", "bottom"}, []string{"bottom"}},
		{[]string{"left", "bottom"}, []string{"bottom"}},
		{[]string{"left", "center"}, []string{"left"}},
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
	layout := Normalize(map[string]any{"zones": map[string]any{"left": list("details")},
		"hidden": list("bottom"), "sizes": map[string]any{"left": 0.3}}, panels)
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
		"hidden": []string{"bottom"},
	}
	got := Normalize(saved, panels)
	if z := got.Zones["left"]; len(z) != 2 || z[0] != "details" || z[1] != "explorer" {
		t.Errorf("zones %v", got.Zones)
	}
	if len(got.Hidden) != 1 || got.Hidden[0] != "bottom" {
		t.Errorf("hidden %v", got.Hidden)
	}
	saved["current"] = map[string]any{"left": "explorer"}
	again := Normalize(Normalize(saved, panels).ConfigValue(), panels)
	if again.Current["left"] != "explorer" {
		t.Errorf("current %v", again.Current)
	}
}
