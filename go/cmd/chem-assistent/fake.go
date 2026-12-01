package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"time"

	"github.com/StarmanMartin/ChemAssistent/go/internal/ui"
	"github.com/StarmanMartin/ChemAssistent/go/internal/ui/replay"
)

const answer = "## Result\n\nI found **3 samples** in the collection `Main Test`:\n\n" +
	"| Sample | Amount | Purity |\n|---|---:|---|\n| API-1 | 5 mg | 98 % |\n| API-2 | 7 mg | 95 % |\n| API-3 | 12 mg | 99 % |\n\n" +
	"Next steps:\n- open [the sample](https://eln.example.org/mydb/collections/1/samples/2)\n" +
	"- run `instance.get_sample(2)`\n  - then **save** it\n\n" +
	"```python\nfor s in samples:\n    print(s.name, s.amount < 20)\n```\n\nDone."

// fakeAnswer streams text word by word from a goroutine, like the agent will.
func fakeAnswer(chat *ui.ChatPanel, text string) {
	ui.Run(func() { chat.SetBusy(true, "Thinking…") })
	for _, w := range strings.SplitAfter(text, " ") {
		time.Sleep(15 * time.Millisecond)
		ui.Run(func() { chat.StreamText(w) })
	}
	ui.Run(func() {
		chat.SetBusy(false, "")
		chat.AddRating(func(int) {}, 0)
	})
}

func streamDemo(chat *ui.ChatPanel) {
	cwd, _ := os.Getwd()
	ui.Run(func() {
		chat.SetSelection([]ui.SelectionItem{{Text: `sample API-12 "Ethanol" (sample id 345)`, Label: "API-12 Ethanol", Icon: "folder-symbolic"}})
		chat.Attachments().Attach([]string{"go.mod", cwd})
		chat.AddUser("Which samples are in my collection Main Test?", []string{"go.mod", cwd}, chat.SelectedTexts())
		chat.SetBusy(true, "Thinking…")
		chat.AddNote("Listing the collection", "system-run-symbolic", "")
	})
	time.Sleep(200 * time.Millisecond)
	ui.Run(func() { chat.AddImage("view_page: figure 1, page 2", fakePNG(), "/tmp/figure.png") })
	for _, w := range strings.SplitAfter(answer, " ") {
		time.Sleep(10 * time.Millisecond)
		ui.Run(func() { chat.StreamText(w) })
	}
	ui.Run(func() {
		chat.SetBusy(false, "")
		chat.AddRating(func(int) {}, 1)
		chat.AddNote("The model answered with an error: 429 rate limited.", "dialog-error-symbolic", "request-error",
			ui.Action{Label: "Retry", Callback: func() { chat.AddNote("Retrying…", "", "") }},
			ui.Action{Label: "Change model…", Callback: func() {}})
	})
}

func replayDemo(chat *ui.ChatPanel) {
	var items []replay.Item
	for i := 0; i < 30; i++ {
		items = append(items,
			replay.Item{Kind: "user", Text: "Question number " + string(rune('A'+i%26)) + " about the samples"},
			replay.Item{Kind: "note", Text: "Reading the collection", Icon: "system-run-symbolic", CSS: "dim"},
			replay.Item{Kind: "assistant", Text: strings.Repeat("An answer with **bold** text and `code`. ", 40) + "\n\n" + strings.Repeat("More lines of answer text here.\n", 60)})
	}
	chat.Replay(items)
}

func fakePNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 255 / 400), uint8(y * 255 / 300), 160, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
