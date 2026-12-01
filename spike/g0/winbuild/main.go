// Command winbuild is the G0 spike's minimal GTK 3 + GtkSourceView 4 app for the Windows
// bundle. "-self-test" opens a window with a Python-highlighted SourceView, sets and reads
// back text, saves a PNG of the window and writes OK to selftest-result.txt (and stdout).
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

const sample = "import chemotion_api\n\ndef run(instance):\n    # list the collections\n    return [c.label for c in instance.get_root_collection().children]\n"

func main() {
	selfTest := flag.Bool("self-test", false, "open a window, check the SourceView, write a PNG, print OK and exit")
	out := flag.String("out", "", "folder for selftest-result.txt and selftest.png (default: next to the exe)")
	flag.Parse()
	if *out == "" {
		if exe, err := os.Executable(); err == nil {
			*out = filepath.Dir(exe)
		} else {
			*out = "."
		}
	}
	if *selfTest {
		os.Exit(selfTestMain(*out))
	}
	os.Exit(appMain())
}

func appMain() int {
	setupBundle()
	gtk.Init(nil)
	win, _, err := buildWindow()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	win.Connect("destroy", gtk.MainQuit)
	win.ShowAll()
	gtk.Main()
	return 0
}

func buildWindow() (*gtk.Window, *SourceView, error) {
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		return nil, nil, err
	}
	win.SetTitle("ChemAssistent Go spike")
	win.SetDefaultSize(640, 360)
	sv, err := NewSourceView()
	if err != nil {
		return nil, nil, err
	}
	sc, err := gtk.ScrolledWindowNew(nil, nil)
	if err != nil {
		return nil, nil, err
	}
	sc.Add(sv)
	win.Add(sc)
	return win, sv, nil
}

// selfTestMain returns the exit code. The result also goes to selftest-result.txt because
// the GUI build (-H=windowsgui) has no console to print to.
func selfTestMain(out string) (code int) {
	var log []string
	say := func(f string, a ...any) { log = append(log, fmt.Sprintf(f, a...)) }
	finish := func(err error) {
		if err != nil {
			say("FAIL: %v", err)
			code = 1
		} else {
			say("OK")
		}
		text := ""
		for _, l := range log {
			text += l + "\n"
		}
		fmt.Print(text)
		os.WriteFile(filepath.Join(out, "selftest-result.txt"), []byte(text), 0o644)
	}
	say("%s", setupBundle())
	if err := gtk.InitCheck(nil); err != nil {
		finish(fmt.Errorf("gtk init: %w", err))
		return
	}
	win, sv, err := buildWindow()
	if err != nil {
		finish(err)
		return
	}
	if !sv.SetLanguage("python3") {
		finish(fmt.Errorf("GtkSourceView has no language python3 (language-specs missing from the bundle?)"))
		return
	}
	say("language %s", sv.LanguageName())
	if !sv.SetScheme("classic") {
		finish(fmt.Errorf("style scheme classic missing"))
		return
	}
	buf, err := sv.GetBuffer()
	if err != nil {
		finish(err)
		return
	}
	buf.SetText(sample)
	start, end := buf.GetBounds()
	got, err := buf.GetText(start, end, true)
	if err != nil || got != sample {
		finish(fmt.Errorf("text read back differs (err %v)", err))
		return
	}
	say("text round trip %d bytes", len(got))

	var runErr error
	win.ShowAll()
	// Give GTK time to map and draw the window, then capture it from the main loop.
	glib.TimeoutAdd(1000, func() bool {
		runErr = capture(win, filepath.Join(out, "selftest.png"), say)
		gtk.MainQuit()
		return false
	})
	// Safety net: never hang the CI job.
	glib.TimeoutAdd(20000, func() bool { runErr = fmt.Errorf("timeout"); gtk.MainQuit(); return false })
	gtk.Main()
	win.Destroy()
	finish(runErr)
	return
}

func capture(win *gtk.Window, path string, say func(string, ...any)) error {
	gw, err := win.GetWindow()
	if err != nil {
		return fmt.Errorf("no gdk window: %w", err)
	}
	w, h := gw.WindowGetWidth(), gw.WindowGetHeight()
	if w < 100 || h < 100 {
		return fmt.Errorf("window too small: %dx%d", w, h)
	}
	pb, err := gw.PixbufGetFromWindow(0, 0, w, h)
	if err != nil {
		return fmt.Errorf("pixbuf from window: %w", err)
	}
	if err := pb.SavePNG(path, 6); err != nil {
		return fmt.Errorf("save png (pixbuf PNG loader missing?): %w", err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() < 1000 {
		return fmt.Errorf("png missing or tiny")
	}
	say("png %dx%d %d bytes", w, h, st.Size())
	return nil
}
