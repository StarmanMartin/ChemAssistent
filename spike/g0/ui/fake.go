package main

import (
	"strings"
	"time"
)

const fakeAnswer = "I'll **list the collections** first and then count the samples in each.\n\n" +
	"The call is read-only, so it is safe to run:\n\n" +
	"```python\n" +
	"# list the collections with their sample count\n" +
	"root = instance.get_root_collection()\n" +
	"rows = []\n" +
	"for child in root.children:\n" +
	"    rows.append({'label': child.label, 'samples': len(child.get_samples())})\n" +
	"result = rows\n" +
	"```\n\n" +
	"| collection | samples |\n|---|---|\n| CO2 reduction | 12 |\n| Blanks | 3 |\n\n" +
	"- results appear in the **Results** panel on the right\n" +
	"- see the [ELN docs](https://chemotion.net/docs) for the element types, or run `help(instance)`\n"

// tokens splits text into word-sized tokens like an SSE stream delivers them.
func tokens(text string) []string {
	var out []string
	var cur strings.Builder
	for _, r := range text {
		cur.WriteRune(r)
		if r == ' ' || r == '\n' {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// streamFake sends the fake answer token by token every 50 ms from a goroutine.
// emit must hand the token over to the GTK main thread (glib.IdleAdd); stop
// aborts the stream.
func streamFake(emit func(token string), done func(), stop <-chan struct{}) {
	go func() {
		defer done()
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for _, tok := range tokens(fakeAnswer) {
			select {
			case <-stop:
				return
			case <-t.C:
				emit(tok)
			}
		}
	}()
}
