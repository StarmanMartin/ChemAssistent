package app

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
)

func conversationLinksOf(c *collector) []Link {
	var out []Link
	for _, ev := range c.all() {
		if l, ok := ev.(LinkAdded); ok && l.Link.Section == "Conversation" {
			out = append(out, l.Link)
		}
	}
	return out
}

func TestConversationLinksAfterASavedTurn(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Hello."})
	e.runner.notebook = "http://jupyter.test/lab/tree/ChemAssistent/20260101-x/analysis.ipynb"
	withUploads(e)
	conv := e.start(StartOptions{Text: "Hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	deadline := time.Now().Add(5 * time.Second)
	for len(conversationLinksOf(e.col)) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	links := conversationLinksOf(e.col)
	if len(links) != 2 {
		t.Fatalf("links = %+v", links)
	}
	if links[0].Text != LocalNotebookText || links[0].URL != FileURI(history.Path(conv.ID())) || !strings.HasPrefix(links[0].URL, "file://") {
		t.Errorf("local link = %+v", links[0])
	}
	if _, err := os.Stat(history.Path(conv.ID())); err != nil {
		t.Errorf("the linked file is not there: %v", err)
	}
	if links[1].Text != JupyterNotebookText || links[1].URL != "http://jupyter.test/lab/tree/ChemAssistent/20260101-x/conversation.ipynb" {
		t.Errorf("jupyter link = %+v", links[1])
	}
	// More saves add nothing.
	conv.SaveHistory()
	conv.conversationLinks(false)
	time.Sleep(100 * time.Millisecond)
	if n := len(conversationLinksOf(e.col)); n != 2 {
		t.Errorf("%d links after another save", n)
	}
	conv.Close()
	conv.Wait()
}

func TestConversationLinksWithoutJupyterCopyAndOnFailure(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Hello."})
	up := withUploads(e)
	up.fail = true
	conv := e.start(StartOptions{Text: "Hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	time.Sleep(300 * time.Millisecond)
	links := conversationLinksOf(e.col)
	if len(links) != 1 || links[0].Text != LocalNotebookText {
		t.Fatalf("a failed upload must leave only the local link: %+v", links)
	}
	conv.Close()
	conv.Wait()
}

func TestConversationLinksOnContinue(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Hello."})
	e.runner.notebook = "http://jupyter.test/lab/tree/ChemAssistent/id/analysis.ipynb"
	up := withUploads(e)
	conv := e.start(StartOptions{Text: "Hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()

	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	uploadsBefore := up.count()
	again.Begin()
	again.ShowSaved()
	var links []Link
	deadline := time.Now().Add(5 * time.Second)
	for links = conversationLinksOf(e.col); len(links) < 2 && time.Now().Before(deadline); links = conversationLinksOf(e.col) {
		time.Sleep(10 * time.Millisecond)
	}
	if up.count() <= uploadsBefore {
		t.Error("the continued conversation was not uploaded again")
	}
	if len(links) != 2 || links[0].Text != LocalNotebookText || links[1].Text != JupyterNotebookText ||
		!strings.HasSuffix(links[1].URL, "/ChemAssistent/id/conversation.ipynb") {
		t.Fatalf("links at load = %+v", links)
	}
}

// A continued conversation whose upload fails gets no JupyterLab link (it would point to a missing file).
func TestConversationLinksOnContinueWithoutUpload(t *testing.T) {
	e := newEnv(t, fakeai.Turn{Content: "Hello."})
	e.runner.notebook = "http://jupyter.test/lab/tree/ChemAssistent/id/analysis.ipynb"
	up := withUploads(e)
	conv := e.start(StartOptions{Text: "Hi"})
	conv.Begin()
	e.col.waitFor(isTurnEnded("done"), 0)
	conv.Close()
	conv.Wait()

	up.mu.Lock()
	up.fail = true
	up.mu.Unlock()
	e.col = newCollector(t)
	again, err := e.app.NewConversation(StartOptions{ResumeID: conv.ID()}, e.col.sink)
	if err != nil {
		t.Fatal(err)
	}
	again.Begin()
	again.ShowSaved()
	time.Sleep(300 * time.Millisecond)
	links := conversationLinksOf(e.col)
	if len(links) != 1 || links[0].Text != LocalNotebookText {
		t.Fatalf("links = %+v", links)
	}
	again.Close()
	again.Wait()
}
