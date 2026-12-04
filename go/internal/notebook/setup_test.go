package notebook

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func setupDoc(t *testing.T, s *Setup) *Doc {
	return &Doc{ID: "s", Setup: s, Messages: []json.RawMessage{
		raw(t, map[string]any{"role": "user", "content": "count"}),
		raw(t, map[string]any{"role": "assistant", "content": "", "tool_calls": []any{map[string]any{"id": "c1", "type": "function",
			"function": map[string]any{"name": "execute_python", "arguments": `{"purpose":"p","code":"print(1)"}`}}}}),
		raw(t, map[string]any{"role": "tool", "tool_call_id": "c1", "content": "1"}),
		raw(t, map[string]any{"role": "assistant", "content": "One."})},
		Cards: []Card{{CallID: "c1", Number: 1, Target: "chemotion", State: StateDone, Code: "print(1)", Stdout: "1\n"}}}
}

// G15 (T40): the setup cell comes first, is never executed, carries the ELN URL and the release folder
// but no credential, and is ignored on reading.
func TestSetupCellOnTop(t *testing.T) {
	s := &Setup{ELNURL: "https://user:secret@eln.example.org/?token=abc#x", VerifyTLS: false, ReleaseDir: "~/.chemassistent/chemotionapi/v402.0.1"}
	data, err := Marshal(setupDoc(t, s))
	if err != nil {
		t.Fatal(err)
	}
	var n nb
	if err := json.Unmarshal(data, &n); err != nil {
		t.Fatal(err)
	}
	head, code := n.Cells[0], n.Cells[1]
	if head.CellType != "markdown" || head.Metadata.C["role"] != RoleSetup || !strings.Contains(strings.Join(head.Source, ""), "never runs it") {
		t.Fatalf("header %+v", head)
	}
	if code.CellType != "code" || code.Metadata.C["role"] != RoleSetup || code.ExecutionCount != nil || len(code.Outputs) != 0 {
		t.Fatalf("setup cell %+v", code)
	}
	src := strings.Join(code.Source, "")
	for _, want := range []string{"ELN_URL = 'https://eln.example.org/'", "VERIFY_TLS = False",
		"RELEASE_DIR = os.path.expanduser('~/.chemassistent/chemotionapi/v402.0.1')", `getpass("Chemotion API token: ")`,
		"from chemotion_api import Instance", "instance = Instance(ELN_URL, verify_ssl=VERIFY_TLS)", "exchange = Path.cwd()"} {
		if !strings.Contains(src, want) {
			t.Errorf("setup cell lacks %q:\n%s", want, src)
		}
	}
	for _, leak := range []string{"secret", "abc", "user:", "__ELN_URL__", "__RELEASE_DIR__", "__VERIFY_TLS__"} {
		if strings.Contains(string(data), leak) {
			t.Errorf("the notebook holds %q", leak)
		}
	}
	if n.Cells[2].Metadata.C["role"] != RoleUser {
		t.Errorf("the conversation starts after the setup cells: %v", n.Cells[2].Metadata.C)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Cards) != 1 || back.Cards[0].Code != "print(1)" || back.Setup == nil || back.Setup.ReleaseDir != s.ReleaseDir || back.Setup.VerifyTLS {
		t.Fatalf("round trip: cards %+v setup %+v", back.Cards, back.Setup)
	}
	if len(back.Messages) != 4 || back.Setup.ELNURL != "https://eln.example.org/" {
		t.Errorf("messages %d, setup %+v", len(back.Messages), back.Setup)
	}
}

// Without Chemotion the cell only sets `exchange`; without Setup there is no setup cell.
func TestSetupCellVariants(t *testing.T) {
	code := SetupCode(Setup{})
	if strings.Contains(code, "chemotion_api") || !strings.Contains(code, "exchange = Path.cwd()") {
		t.Errorf("exchange-only cell:\n%s", code)
	}
	if c := SetupCode(Setup{ELNURL: "http://eln", VerifyTLS: true}); !strings.Contains(c, "VERIFY_TLS = True") ||
		!strings.Contains(c, "RELEASE_DIR = os.path.expanduser('')") {
		t.Errorf("defaults:\n%s", c)
	}
	data, _ := Marshal(setupDoc(t, nil))
	var n nb
	_ = json.Unmarshal(data, &n)
	if n.Cells[0].Metadata.C["role"] != RoleUser {
		t.Errorf("no setup: first cell %v", n.Cells[0].Metadata.C)
	}
}

// The user runs and edits the setup cell in JupyterLab (outputs, a token typed into the code): the
// conversation still reads back the same, and the next save writes the cell afresh from the metadata.
func TestEditedSetupCellIsIgnored(t *testing.T) {
	s := &Setup{ELNURL: "https://eln", VerifyTLS: true, ReleaseDir: "~/r/v402.0.1"}
	data, _ := Marshal(setupDoc(t, s))
	var file map[string]any
	_ = json.Unmarshal(data, &file)
	cell := file["cells"].([]any)[1].(map[string]any)
	cell["source"] = []any{"TOKEN = 'typed-secret'\n", "instance = 1"}
	cell["execution_count"] = 3
	cell["outputs"] = []any{map[string]any{"output_type": "stream", "name": "stdout", "text": []any{"Logged in.\n"}}}
	edited, _ := json.Marshal(file)
	back, err := Parse(edited)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Parse(data)
	if !reflect.DeepEqual(back.Cards, want.Cards) || !reflect.DeepEqual(back.Setup, want.Setup) || len(back.Messages) != len(want.Messages) {
		t.Fatalf("an edited setup cell changed the conversation:\n%+v\n%+v", back, want)
	}
	again, _ := Marshal(back)
	fresh, _ := Marshal(want)
	if strings.Contains(string(again), "typed-secret") || string(again) != string(fresh) {
		t.Error("the next save must write the setup cell afresh")
	}
}

// T41: the user's message sits in a tinted box with a "You" label; attachments by name; a "</div>" in
// the message cannot close the box.
func TestUserBox(t *testing.T) {
	got := UserBox("Count </DIV> the samples", []string{"/tmp/x/a.csv", `C:\y\b.pdf`})
	want := `<div style="` + UserBoxStyle + `">` + "\n\n**🧑 You**\n\nCount &lt;/DIV> the samples\n\n📎 `a.csv`, `b.pdf`\n\n</div>"
	if got != want {
		t.Errorf("box\n%q\nwant\n%q", got, want)
	}
	if strings.Count(got, "</div>") != 1 {
		t.Error("one closing div")
	}
	// Case folding that changes the byte length (İ, Ⱥ) must neither panic nor shift the escape.
	for in, want := range map[string]string{"İ</div>": "İ&lt;/div>", "ȺȺȺȺȺȺ</Div": "ȺȺȺȺȺȺ&lt;/Div", "a</di": "a</di"} {
		if got := escapeDivClose(in); got != want {
			t.Errorf("escapeDivClose(%q) = %q, want %q", in, got, want)
		}
	}
	if UserBox("", nil) != `<div style="`+UserBoxStyle+`">`+"\n\n**🧑 You**\n\n</div>" {
		t.Error("an empty message (attachments only)")
	}
}

func TestSafeURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://u:p@eln.kit.edu/path?x=1#f": "https://eln.kit.edu/path",
		" http://localhost:3579 ":            "http://localhost:3579",
		"not a url":                          "not a url",
		"u:p@eln.kit.edu/path?token=x#f":     "eln.kit.edu/path",
		"localhost:3579?token=x":             "localhost:3579",
	} {
		if got := SafeURL(in); got != want {
			t.Errorf("SafeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// CHEMASSISTENT_NB_DEMO=<file> writes a sample conversation notebook (setup cell, user boxes, a card)
// for a look in JupyterLab.
func TestWriteDemoNotebook(t *testing.T) {
	out := os.Getenv("CHEMASSISTENT_NB_DEMO")
	if out == "" {
		t.Skip("set CHEMASSISTENT_NB_DEMO to write the demo notebook")
	}
	d := setupDoc(t, &Setup{ELNURL: "https://eln.example.org", VerifyTLS: true, ReleaseDir: "~/.chemassistent/chemotionapi/v402.0.1"})
	d.Messages[0] = raw(t, map[string]any{"role": "user", "content": "How many samples are in **AIExamples/Main Test**?\n\nList their names, too."})
	d.Messages = append(d.Messages, raw(t, map[string]any{"role": "user", "content": "Thanks! Now plot their molecular weights."}),
		raw(t, map[string]any{"role": "assistant", "content": "Here is the plot of the **12** samples."}))
	data, err := Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
