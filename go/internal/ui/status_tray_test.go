package ui

import (
	"testing"

	"github.com/StarmanMartin/ChemAssistent/go/internal/tray"
)

func TestStatusTrayMenuAndClicks(t *testing.T) {
	gtkTest(t)
	var got []string
	items := func(extra ...tray.Item) []tray.Item {
		list := []tray.Item{
			{Label: "Ask Chemotion…", OnClick: func() { got = append(got, "ask") }},
			{Label: "New conversation", OnClick: func() { got = append(got, "new") }},
		}
		list = append(list, extra...)
		return append(list, tray.Item{Separator: true},
			tray.Item{Label: "Settings…", OnClick: func() { got = append(got, "settings") }},
			tray.Item{Label: "Quit", OnClick: func() { got = append(got, "quit") }})
	}
	tr, err := NewStatusTray(StatusTrayOptions{Title: "ChemAssistent", Tooltip: "ChemAssistent: ask Chemotion",
		OnActivate: func() { got = append(got, "left click") }, Menu: items()})
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	if !tr.Visible() {
		t.Fatal("icon not visible")
	}
	tr.Activate()
	tr.Popup() // opens the menu at the pointer (no real tray on the test display): must not crash
	for _, label := range []string{"Ask Chemotion…", "New conversation", "Settings…", "Quit"} {
		if !tr.Click(label) {
			t.Fatalf("no entry %q", label)
		}
	}
	want := []string{"left click", "ask", "new", "settings", "quit"}
	if len(got) != len(want) {
		t.Fatalf("%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%v", got)
		}
	}
	// The job entries replace the menu (from another goroutine, applied on the main loop).
	tr.SetMenu(items(tray.Item{Label: "Job done: x – continue…", OnClick: func() { got = append(got, "job") }},
		tray.Item{Label: "2 background jobs running", Disabled: true}))
	pumpUntil(t, "the new menu", func() bool { return len(tr.Items()) == 7 })
	if !tr.Click("Job done: x – continue…") || tr.Click("2 background jobs running") || got[len(got)-1] != "job" {
		t.Fatalf("job entries: %v", got)
	}
	tr.Close()
	tr.Close() // twice is fine
	tr.Activate()
	if len(got) != len(want)+1 {
		t.Fatalf("a closed icon must not call back: %v", got)
	}
}
