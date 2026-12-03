package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gotk3/gotk3/gdk"
	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/fakeai"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeapp"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/fakeeln"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

const shotAnswer = "## Result\n\nI found **3 samples** in the collection `Main Test`:\n\n" +
	"| Sample | Amount | Purity |\n|---|---:|---|\n| API-1 | 5 mg | 98 % |\n| API-2 | 7 mg | 95 % |\n| API-3 | 12 mg | 99 % |\n\n" +
	"Next steps:\n- open [the sample](https://eln.example.org/mydb/collections/1/samples/2)\n- run `instance.get_sample(2)`\n"

// runShot runs the window against a fake app and writes prompt.png, grown.png and model-menu.png.
func runShot(dir string) error {
	root, err := os.MkdirTemp("", "chem-assistent-shot")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	env, err := fakeapp.New(root, func(k, v string) { os.Setenv(k, v) },
		fakeai.Turn{Content: shotAnswer})
	if err != nil {
		return err
	}
	defer env.Close()
	_ = env.SeedHistory("11111111-aaaa", "Which samples are in Main Test?", "Which samples are in Main Test?", "Three samples.")
	_ = env.SeedHistoryWithCards("33333333-cccc", "Yields of the last three runs", fakeapp.ReplayCards(),
		"What were the yields of the last three runs?", "The first reaction gave 82 %; the third failed on a missing key.")
	_ = env.SeedHistory("22222222-bbbb", "Export the reactions of last week", "Export the reactions of last week", "Done.")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	s := &shell{app: env.App, source: fakeeln.New()}
	s.showPrompt()
	win := s.win
	shoot := func(name string) {
		path := filepath.Join(dir, name+".png")
		ww, hh := win.GtkWindow().GetSize()
		fmt.Println("screenshot:", path, win.Screenshot(path), "window", ww, hh, "maximized", win.GtkWindow().IsMaximized())
	}
	shootRoot := func(name string) {
		path := filepath.Join(dir, name+".png")
		screen, err := gdk.ScreenGetDefault()
		if err == nil {
			var root *gdk.Window
			if root, err = screen.GetRootWindow(); err == nil {
				err = gtkx.WindowPNG(root, path)
			}
		}
		fmt.Println("screenshot (screen):", path, err)
	}
	steps := []struct {
		after time.Duration
		do    func()
	}{
		{800 * time.Millisecond, func() { shoot("prompt") }},
		{0, func() { win.SetPromptText("Which samples are in my collection Main Test?"); win.Submit() }},
		{4000 * time.Millisecond, func() { shoot("grown") }},
		{0, func() { win.OpenModelMenu() }},
		{1000 * time.Millisecond, func() { shootRoot("model-menu") }},
		{0, func() { win.Resume("33333333-cccc") }},
		{3000 * time.Millisecond, func() { shoot("replayed") }},
		{0, func() { gtk.MainQuit() }},
	}
	var run func(i int)
	run = func(i int) {
		if i >= len(steps) {
			return
		}
		glib.TimeoutAdd(uint(steps[i].after.Milliseconds())+1, func() bool {
			steps[i].do()
			run(i + 1)
			return false
		})
	}
	run(0)
	glib.TimeoutAdd(60000, func() bool { gtk.MainQuit(); return false })
	gtk.Main()
	return nil
}
