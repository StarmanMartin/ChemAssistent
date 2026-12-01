package detailslogic

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func eq(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func ptr(s string) *string { return &s }

func TestTypeLabel(t *testing.T) {
	eq(t, TypeLabel("research_plan"), "Research plan")
	eq(t, TypeLabel("sample"), "Sample")
	eq(t, TypeLabel(""), "")
	eq(t, TypeLabel("sBMM_sample"), "Sbmm sample")
}

func TestLinkedMentionSample(t *testing.T) {
	item := Item{Type: "sample", ID: 7, Collection: "A/B", CollectionID: 3}
	model := Model{Title: "Ethanol", Subtitle: "API-12 · C2H6O"}
	eq(t, LinkedMention(item, model), `sample API-12 "Ethanol" (sample id 7 in collection "A/B")`)
}

func TestLinkedMentionSharedAndModelFields(t *testing.T) {
	item := Item{Type: "research_plan", ID: 2, Collection: "X", Shared: true, CollectionID: 5}
	model := Model{Title: "Plan", Subtitle: "", ShortLabel: ptr(""), Name: ptr("Plan")}
	eq(t, LinkedMention(item, model), `research plan "Plan" (research_plan id 2 in shared collection "X")`)
}

func TestLinkedMentionNeedsCollection(t *testing.T) {
	eq(t, LinkedMention(Item{Type: "sample", ID: 1}, Model{Title: "x"}), "")
	eq(t, LinkedMention(Item{Type: "sample", Collection: "A"}, Model{Title: "x"}), "")
	eq(t, LinkedMention(Item{ID: 1, Collection: "A"}, Model{Title: "x"}), "")
}

func TestInheritCollectionRoundtrip(t *testing.T) {
	origin := Item{Collection: "A", Shared: true, CollectionID: 9}
	if got := LinkedCollection(InheritCollection(origin)); got != (Collection{Path: "A", Shared: true, ID: 9}) {
		t.Errorf("%+v", got)
	}
}

const element = `sample API-12 "Ethanol" (sample id 345 in collection "A/B")`

func TestMentionsAreReferencesOnly(t *testing.T) {
	analysis := Analysis{ID: 12, Name: "NMR 1"}
	eq(t, AnalysisMention(map[string]any{"text": element}, analysis), `analysis "NMR 1" (analysis id 12) of `+element)
	eq(t, FileMention(element, analysis, File{ID: 34, Name: "x.jdx"}), `file "x.jdx" (attachment id 34) of `+element)
	eq(t, AnalysisMention(map[string]any{}, analysis), `analysis "NMR 1" (analysis id 12)`)
	eq(t, AnalysisMention(Item{Text: element}, analysis), `analysis "NMR 1" (analysis id 12) of `+element)
	// JSON numbers arrive as float64; ids print as integers.
	eq(t, AnalysisMention(nil, Analysis{ID: float64(12), Name: "Ä\"x"}), `analysis "Ä\"x" (analysis id 12)`)
}

func TestMentionText(t *testing.T) {
	eq(t, MentionText("Sample", &MentionItem{Type: "sample", ID: 345, ShortLabel: "API-12", Name: "Ethanol"}, Collection{Path: "A/B"}),
		element)
	eq(t, MentionText("", nil, Collection{Path: "Ä/B", Shared: true, ID: 4}), `shared collection "Ä/B" (id 4)`)
	eq(t, MentionText("", nil, Collection{Path: "x"}), `collection "x" (id None)`)
}

func TestHumanSizeAndConfirmation(t *testing.T) {
	eq(t, HumanSize(0), "0 B")
	eq(t, HumanSize(1234), "1.2 kB")
	eq(t, HumanSize(52_000_000), "52 MB")
	eq(t, HumanSize(nil), "")
	eq(t, HumanSize("999"), "999 B")
	eq(t, HumanSize(float64(1_500_000_000)), "1.5 GB")
	if NeedsConfirmation(MaxDownloadBytes) || !NeedsConfirmation(MaxDownloadBytes+1) || NeedsConfirmation(nil) {
		t.Error("limit")
	}
	if !NeedsConfirmation(float64(MaxDownloadBytes+1)) || !NeedsConfirmation("60000000") || NeedsConfirmation("x") {
		t.Error("types")
	}
}

func TestSanitizeName(t *testing.T) {
	if got := SanitizeName("../../etc/passwd", "file"); strings.Contains(got, "/") || strings.HasPrefix(SanitizeName("../x", "file"), ".") {
		t.Error(got)
	}
	eq(t, SanitizeName("..", "file"), "file")
	eq(t, SanitizeName("", "f"), "f")
	eq(t, SanitizeName(`a\b:c.txt`, "file"), "a_b_c.txt")
	long := SanitizeName(strings.Repeat("x", 300)+".jdx", "file")
	if utf8.RuneCountInString(long) > MaxNameChars || !strings.HasSuffix(long, ".jdx") {
		t.Error(long)
	}
	eq(t, SanitizeName("nul.txt", "file"), "_nul.txt")
	eq(t, SanitizeName("COM3", "file"), "_COM3")
	eq(t, SanitizeName("  name. . ", "file"), "name")
	if got := SanitizeName(strings.Repeat("ä", 200), "file"); utf8.RuneCountInString(got) != MaxNameChars {
		t.Error(utf8.RuneCountInString(got))
	}
}

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	eq(t, UniquePath(dir, "a.txt"), filepath.Join(dir, "a.txt"))
	_ = os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o600)
	eq(t, UniquePath(dir, "a.txt"), filepath.Join(dir, "a (2).txt"))
	_ = os.WriteFile(filepath.Join(dir, "a (2).txt"), []byte("x"), 0o600)
	eq(t, UniquePath(dir, "a.txt"), filepath.Join(dir, "a (3).txt"))
	_ = os.WriteFile(filepath.Join(dir, ".hidden"), []byte("x"), 0o600)
	eq(t, UniquePath(dir, ".hidden"), filepath.Join(dir, ".hidden (2)"))
	_ = os.WriteFile(filepath.Join(dir, "noext"), []byte("x"), 0o600)
	eq(t, UniquePath(dir, "noext"), filepath.Join(dir, "noext (2)"))
}

func TestJupyterAndOpenPaths(t *testing.T) {
	dir := t.TempDir()
	item := Item{Type: "sample", ID: 345, ShortLabel: "API-12"}
	analysis, file := Analysis{ID: 12, Name: "NMR/1"}, File{ID: 34, Name: "../x.jdx"}
	path := JupyterPath(dir, item, analysis, file)
	eq(t, path, filepath.Join(dir, "chemotion", "API-12", "NMR_1", "_x.jdx"))
	eq(t, RelativeToExchange(dir, path), "chemotion/API-12/NMR_1/_x.jdx")
	got := JupyterPath(dir, Item{Type: "reaction", ID: 5}, analysis, file)
	eq(t, filepath.Base(filepath.Dir(filepath.Dir(got))), "reaction-5")
	eq(t, OpenPath(dir, file), filepath.Join(dir, "34", "_x.jdx"))
	eq(t, RelativeToExchange(dir, filepath.Join(filepath.Dir(dir), "elsewhere", "f")), filepath.Join(filepath.Dir(dir), "elsewhere", "f"))
	eq(t, JupyterPath(dir, Item{Type: "sample", ID: 1}, Analysis{ID: 9}, File{ID: 2}),
		filepath.Join(dir, "chemotion", "sample-1", "analysis-9", "attachment-2"))
}

func TestCheckableMarkupTurnsLinksIntoSpans(t *testing.T) {
	markup := `see <a href="https://example.org/?a=1&amp;b=2">the <b>docs</b></a> and <tt>x</tt>`
	eq(t, CheckableMarkup(markup), `see <span>the <b>docs</b></span> and <tt>x</tt>`)
}

// test_checkable_markup_is_accepted_by_pango needs Pango (GTK): not portable
// to Go; the string transformation is the part tested above.

// json.dumps(ensure_ascii=False) keeps U+2028/U+2029 and escapes a backslash.
func TestJSONStringLikePython(t *testing.T) {
	if got, want := jsonString("a\u2028b\u2029 \\u2028 \"q\"\x01é"), "\"a\u2028b\u2029 \\\\u2028 \\\"q\\\"\\u0001é\""; got != want {
		t.Errorf("%q != %q", got, want)
	}
}
