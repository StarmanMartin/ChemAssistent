package ui

import "github.com/gotk3/gotk3/gtk"

// BottomFollower keeps a scrolled window at the bottom while content arrives, unless the user
// scrolled up. "changed" fires once new content is allocated.
type BottomFollower struct {
	Active bool
}

// NewBottomFollower watches the vertical adjustment of scroller.
func NewBottomFollower(scroller *gtk.ScrolledWindow) *BottomFollower {
	f := &BottomFollower{Active: true}
	adj := scroller.GetVAdjustment()
	adj.Connect("changed", func(a *gtk.Adjustment) {
		if f.Active {
			a.SetValue(a.GetUpper() - a.GetPageSize())
		}
	})
	adj.Connect("value-changed", func(a *gtk.Adjustment) {
		f.Active = a.GetValue() >= a.GetUpper()-a.GetPageSize()-20
	})
	return f
}
