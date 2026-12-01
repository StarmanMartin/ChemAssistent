package main

import "testing"

func TestMarkdown(t *testing.T) {
	cases := []struct{ in, want string }{
		{"hello **bold** and `a<b`", "hello <b>bold</b> and <tt>a&lt;b</tt>"},
		{"# Title", "<b>Title</b>"},
		{"list:\n  - item **x**", "list:\n  • item <b>x</b>"},
		{"see [KIT](https://kit.edu/a?b=1&c=2)", `see <a href="https://kit.edu/a?b=1&amp;c=2">KIT</a>`},
		{"```python\nx = 1 < 2\n```\nafter", "<tt>x = 1 &lt; 2</tt>\nafter"},
		{"```\nunclosed <b>", "<tt>unclosed &lt;b&gt;</tt>"},
		{"| a | bb |\n|---|---|\n| ccc | d |", "<tt><b>a    bb</b>\nccc  d</tt>"},
		{"`code **not bold**` **bold**", "<tt>code **not bold**</tt> <b>bold</b>"},
	}
	for _, c := range cases {
		if got := MarkdownMarkup(c.in); got != c.want {
			t.Errorf("MarkdownMarkup(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
}

func TestTableUnicodeWidth(t *testing.T) {
	got := MarkdownMarkup("| Größe | x |\n|--|--|\n| a | b |")
	want := "<tt><b>Größe  x</b>\na      b</tt>"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestExtractCode(t *testing.T) {
	code, ok := ExtractCode("text\n```python\nprint(1)\nx = 2\n```\nmore")
	if !ok || code != "print(1)\nx = 2" {
		t.Fatalf("got %q %v", code, ok)
	}
	if _, ok := ExtractCode("```python\nunclosed"); ok {
		t.Fatal("unclosed block must not match")
	}
}

func TestFakeAnswerIsValidMarkdown(t *testing.T) {
	if _, ok := ExtractCode(fakeAnswer); !ok {
		t.Fatal("fake answer needs a python block")
	}
	// every prefix (a streaming answer) must give markup without panics
	for i := range fakeAnswer {
		_ = MarkdownMarkup(fakeAnswer[:i])
	}
}
