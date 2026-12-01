// Command chem-assistent is the Go port's desktop app. G5 round 1: only a window with the
// ChatPanel fed by a scripted fake stream (the real app comes with round 2).
//
//	chem-assistent                      # the demo conversation in a window
//	chem-assistent -demo replay         # a saved conversation with "Show earlier messages"
//	chem-assistent -shot DIR            # write DIR/<demo>.png of the window and exit
//
// Under no desktop: GDK_BACKEND=broadway with a broadwayd, or xvfb-run.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/gtkx"
)

func main() {
	shot := flag.String("shot", "", "write a PNG of the window into this directory and exit")
	demo := flag.String("demo", "stream", "stream | replay")
	width := flag.Int("width", 760, "window width")
	height := flag.Int("height", 760, "window height")
	flag.Parse()

	gtk.Init(nil)
	if err := ui.ApplyTheme(); err != nil {
		log.Printf("theme: %v", err)
	}
	win, err := gtk.WindowNew(gtk.WINDOW_TOPLEVEL)
	if err != nil {
		log.Fatal(err)
	}
	win.SetTitle("ChemAssistent")
	win.SetDefaultSize(*width, *height)
	win.Connect("destroy", gtk.MainQuit)

	var chat *ui.ChatPanel
	chat, err = ui.NewChatPanel(func(text string, attachments []string) {
		chat.AddUser(text, attachments, chat.SelectedTexts())
		go fakeAnswer(chat, "You wrote: "+text)
	}, func() { chat.SetBusy(false, "") })
	if err != nil {
		log.Fatal(err)
	}
	win.Add(chat)
	win.ShowAll()

	done := make(chan struct{})
	switch *demo {
	case "replay":
		replayDemo(chat)
		close(done)
	default:
		go func() {
			streamDemo(chat)
			close(done)
		}()
	}
	if *shot != "" {
		go func() {
			<-done
			time.Sleep(1200 * time.Millisecond) // let GTK lay out and the 60 ms render run
			ui.Run(func() {
				if err := os.MkdirAll(*shot, 0o755); err != nil {
					log.Fatal(err)
				}
				path := filepath.Join(*shot, *demo+".png")
				if gw, err := win.GetWindow(); err == nil {
					err = gtkx.WindowPNG(gw, path)
					fmt.Println("screenshot:", path, err)
				}
				gtk.MainQuit()
			})
		}()
		glib.TimeoutAdd(30000, func() bool { gtk.MainQuit(); return false })
	}
	chat.FocusInput()
	gtk.Main()
}
