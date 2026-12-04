package jupyter

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/notebook"
)

// png is a 1x1 PNG.
const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="

func conversationDoc() *notebook.Doc {
	ok := true
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"Plot it"}`),
		json.RawMessage(`{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"execute_jupyter","arguments":"{\"purpose\":\"Plot\",\"code\":\"print(1)\"}"}}]}`),
		json.RawMessage(`{"role":"tool","tool_call_id":"c1","content":"The code ran successfully."}`),
		json.RawMessage(`{"role":"assistant","content":"Here is the plot."}`),
	}
	return &notebook.Doc{ID: "conv-copy", Title: "Plot it", Model: "m", Agent: "api", Created: 1700000000, Updated: 1700000001, Roots: []string{},
		Messages: messages, Cards: []notebook.Card{
			{CallID: "c1", Number: 1, Purpose: "Plot", RawPurpose: "Plot", Target: "jupyter", Tag: "JupyterLab", Language: "python", State: notebook.StateDone,
				Status: "Ran in 0.1 s.", Decision: "run", OK: &ok, Code: "print(1)", Stdout: "1\n", Value: "2", HasValue: true,
				Result: json.RawMessage(`{"a":[1,2]}`), Images: []string{png}},
			{CallID: "c2", Number: 2, Purpose: "Fails", RawPurpose: "Fails", Target: "chemotion", Language: "python", State: notebook.StateFailed,
				Decision: "run", Code: "1/0", Error: "ZeroDivisionError: division by zero\nline 2"},
		}}
}

// The copy of a conversation: uploaded next to analysis.ipynb, read back through the contents API
// (the server accepts it as a notebook), the exchange sync leaves it alone.
func TestLiveConversationCopy(t *testing.T) {
	l := liveSetup(t)
	b := l.bridge("conv-copy")
	data, err := notebook.Marshal(conversationDoc())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PutConversation(l.ctx, data); err != nil {
		t.Fatal(err)
	}
	// A second upload replaces it.
	if err := b.PutConversation(l.ctx, data); err != nil {
		t.Fatal(err)
	}

	raw, err := l.client().ReadNotebook(l.ctx, b.Folder()+"/"+ConversationCopy)
	if err != nil || raw == nil {
		t.Fatalf("not there: %v", err)
	}
	var nb struct {
		NBFormat      int `json:"nbformat"`
		NBFormatMinor int `json:"nbformat_minor"`
		Cells         []struct {
			CellType string `json:"cell_type"`
			ID       string `json:"id"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(raw, &nb); err != nil || nb.NBFormat != 4 || nb.NBFormatMinor < 5 || len(nb.Cells) != 4 {
		t.Fatalf("%v %+v", err, nb)
	}
	for _, c := range nb.Cells {
		if c.ID == "" {
			t.Error("a cell lost its id")
		}
	}
	// And as a file: what the app wrote comes back as the same conversation.
	file, err := l.client().Download(l.ctx, b.Folder()+"/"+ConversationCopy)
	if err != nil {
		t.Fatal(err)
	}
	back, err := notebook.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	if back.Title != "Plot it" || len(back.Messages) != 4 || len(back.Cards) != 2 || back.Cards[0].Images[0] != png ||
		back.Cards[0].Value != "2" || string(back.Cards[0].Result) != `{"a":[1,2]}` || !strings.HasPrefix(back.Cards[1].Error, "ZeroDivisionError") {
		t.Errorf("%+v", back)
	}

	// The exchange sync neither uploads nor downloads it.
	if err := os.MkdirAll(b.LocalDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	down, err := b.SyncDown(l.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range down.Files {
		if strings.Contains(f, ConversationCopy) {
			t.Errorf("synced down: %v", down.Files)
		}
	}
}
