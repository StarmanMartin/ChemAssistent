package resultview

import (
	"strconv"

	"github.com/StarmanMartin/ChemAssistent/go/internal/app"
)

// TabTitleWidth: the tab's label is ellipsized beyond this many characters.
const TabTitleWidth = 22

// Card states that only a card of a saved conversation has (app.CardView.State from the notebook).
const (
	StateRejected  = app.StateRejected
	StateAbandoned = app.StateAbandoned
)

// TabTitle is the text of a card's tab: "#<n> <purpose>" ("Code" without a purpose).
func TabTitle(number int, purpose string) string {
	if purpose == "" {
		purpose = "Code"
	}
	return "#" + strconv.Itoa(number) + " " + purpose
}

// DotTooltip is the tooltip of the state dot.
func DotTooltip(state string) string {
	switch state {
	case app.StateWaiting:
		return "Waiting for your confirmation"
	case app.StateRunning:
		return "Running"
	case app.StateDone:
		return "Ran"
	case app.StateFailed:
		return "Failed or not run"
	case StateRejected:
		return "Rejected"
	case StateAbandoned:
		return "Not decided"
	}
	return state
}

// Closable says whether a tab may be closed: only once its code is decided and ran or failed.
func Closable(state string) bool { return state != app.StateWaiting && state != app.StateRunning }

// Counter is the text next to the heading ("" without waiting cards).
func Counter(waiting int) string {
	if waiting == 0 {
		return ""
	}
	return "· " + strconv.Itoa(waiting) + " waiting for confirmation"
}

// States are the state classes of a card and its dot.
var States = []string{app.StateWaiting, app.StateRunning, app.StateDone, app.StateFailed, StateRejected, StateAbandoned}

// Links is the Links tab's content: every URL once, in sections (app.LinkSections).
type Links struct {
	seen map[string]bool
	n    int
}

// Add registers a link; false when it is empty, a repeat or of an unknown section.
func (l *Links) Add(link app.Link) bool {
	if link.URL == "" || l.seen[link.URL] || !has(app.LinkSections, link.Section) {
		return false
	}
	if l.seen == nil {
		l.seen = map[string]bool{}
	}
	l.seen[link.URL] = true
	l.n++
	return true
}

// Count is the number of links.
func (l *Links) Count() int { return l.n }

// LinksLabel is the Links tab's label: "Links" until the first link, then "Links (n)".
func LinksLabel(n int) string {
	if n == 0 {
		return "Links"
	}
	return "Links (" + strconv.Itoa(n) + ")"
}
