package app

import (
	"os"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/history"
	"github.com/StarmanMartin/ChemAssistent/go/internal/jupyter"
)

// Link texts of the "Conversation" section (WPG13.1).
const (
	LocalNotebookText   = "Conversation notebook (this computer)"
	JupyterNotebookText = "Conversation notebook in JupyterLab"
)

// conversationCopyURL is the link of the conversation.ipynb copy in JupyterLab: the address of the
// analysis notebook (same base, same escaping) with the file name of the copy; "" without JupyterLab.
func (c *Conversation) conversationCopyURL() string {
	if c.uploader() == nil {
		return ""
	}
	u := c.NotebookURL()
	i := strings.LastIndex(u, "/")
	if u == "" || i < 0 {
		return ""
	}
	return u[:i+1] + jupyter.ConversationCopy
}

// conversationLinks adds the links to the conversation's notebook (a saved turn made the file, or it was
// loaded from the history: loaded = true): the file on this computer at once, the copy in JupyterLab
// when the upload has gone through (a failed upload adds nothing); a loaded one is uploaded first.
func (c *Conversation) conversationLinks(loaded bool) {
	file := history.Path(c.id)
	if _, err := os.Stat(file); err != nil {
		return
	}
	c.addLink(Link{Section: "Conversation", Text: LocalNotebookText, URL: FileURI(file)})
	target := c.conversationCopyURL()
	if target == "" {
		return
	}
	if loaded {
		// A continued conversation: its copy may be missing (saved while JupyterLab was unreachable,
		// converted from the old JSON history) or older; put the current file up, link once it is there.
		if data, err := os.ReadFile(file); err == nil {
			c.copyToJupyter(data)
		}
	}
	c.mu.Lock()
	if c.links[target] || c.links["waiting:"+target] {
		c.mu.Unlock()
		return
	}
	c.links["waiting:"+target] = true
	c.mu.Unlock()
	go func() {
		deadline := time.Now().Add(ConversationCopyTimeout + 5*time.Second)
		for time.Now().Before(deadline) && !c.IsClosed() {
			c.copyMu.Lock()
			done := c.copyDone > 0
			c.copyMu.Unlock()
			if done {
				c.addLink(Link{Section: "Conversation", Text: JupyterNotebookText, URL: target})
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		c.mu.Lock()
		delete(c.links, "waiting:"+target)
		c.mu.Unlock()
	}()
}
