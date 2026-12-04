package app

import (
	"reflect"
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jobs"
	"github.com/StarmanMartin/ChemAssistent/go/internal/prompts"
	"github.com/StarmanMartin/ChemAssistent/go/internal/tools"
)

func TestUserTextKeepsOnlyWhatWasTyped(t *testing.T) {
	cases := map[string]string{
		"  plain question ":                                       "plain question",
		"look" + tools.AttachmentNote + "- /a/b (file)":           "look",
		"q" + prompts.SelectionNoteHead + "- x\n":                 "q",
		tools.StoppedNote:                                         "",
		tools.ImagesNote + " images":                              "",
		"/mcp add something":                                      "",
		jobs.ReportHeader + "report" + jobs.UserText:              "",
		jobs.ReportHeader + "report" + jobs.UserText + "and then": "and then",
	}
	for in, want := range cases {
		if got := userText(in); got != want {
			t.Errorf("userText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSentMessagesOrderAndSources(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "A."}, fakeai.Turn{Content: "B."}, fakeai.Turn{Content: "C."})
	// A saved conversation: two messages.
	if _, err := history.SaveWith("20250101-000000-aaaaaa", "old", "m", []map[string]any{
		{"role": "user", "content": "old one"}, {"role": "assistant", "content": "x"},
		{"role": "user", "content": "old two"}, {"role": "user", "content": "/mcp list"},
	}, nil, "api", "", history.Extras{}); err != nil {
		t.Fatal(err)
	}
	conv := e.start(StartOptions{Text: "first open"})
	conv.Begin()
	_, next := e.col.waitFor(isTurnEnded("done"), 0)
	conv.Send(SendOptions{Text: "second open"})
	e.col.waitFor(isTurnEnded("done"), next) // the second turn's end, not the first one again

	done := make(chan struct{})
	e.app.LoadSentHistory(func() { close(done) })
	<-done
	e.app.NoteSent("noted now")
	e.app.NoteSent("first open") // a repeat moves to the front
	want := []string{"first open", "noted now", "second open", "old two", "old one"}
	if got := e.app.SentMessages(); !reflect.DeepEqual(got, want) {
		t.Errorf("SentMessages = %q, want %q", got, want)
	}
	conv.Close()
	conv.Wait()
}

func TestSentMessagesLimits(t *testing.T) {
	e := newEnv(t)
	e.start(StartOptions{})
	for i := 0; i < SentHistoryMessages+20; i++ {
		e.app.NoteSent(string(rune('a'+i%26)) + string(rune('A'+i/26%26)) + string(rune('0'+i/676)))
	}
	if n := len(e.app.SentMessages()); n != SentHistoryMessages {
		t.Errorf("%d messages, want %d", n, SentHistoryMessages)
	}
	e.app.NoteSent("   ")
	e.app.NoteSent("/mcp x")
	if got := e.app.SentMessages(); got[0] == "" || got[0] == "/mcp x" {
		t.Errorf("empty and /mcp texts must not be noted: %q", got[0])
	}
}
