"""Compatibility fixtures for go/internal/ui/markdown (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_markdown.py

Records app.markdown_markup() and details_logic.checkable_markup() for a case table and writes
go/testdata/compat/markdown/cases.json: [{name, text, markup, checkable, valid}] (valid = whether
Pango.parse_markup accepts the checkable markup, i.e. what set_markdown() decides). Go's test
compares byte for byte.
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
OUT = HERE / "markdown"
sys.path.insert(0, str(PYTHON))

FENCE = "`" * 3

CASES = {
    "empty": "",
    "plain": "Hello world",
    "only-newlines": "\n\n\n",
    "surrounding-space": "  \n  text with spaces  \n  ",
    "escapes": "a < b && c > d, 'single' and \"double\" quotes",
    "control-chars": "bell\x07 form\x0c del\x7f nel\x85 tab\there cr\rx",
    "unicode": "Größe ü ä ö – ß, 日本語, 😀 emoji, Ångström 5 Å",
    "bold": "This is **bold** and **more bold** text",
    "bold-unclosed": "This is **not closed",
    "bold-empty": "a **** b",
    "inline-code": "Use `instance.get_sample(1)` here and `x < y`",
    "inline-code-unclosed": "an `unclosed code span",
    "inline-code-bold-inside": "`**not bold**` and **`code in bold`**",
    "link": "See [the docs](https://example.com/a?b=1&c=2) for more",
    "link-bold-label": "[**bold** link](http://example.com)",
    "link-not-http": "[x](ftp://example.com) and [y](javascript:alert(1))",
    "link-space-in-url": "[x](https://example.com/a b)",
    "link-in-code": "`[x](https://example.com)`",
    "heading1": "# Title",
    "heading6": "###### Small",
    "heading7": "####### too many",
    "heading-no-space": "#nospace",
    "heading-bold": "## A **bold** heading with `code`",
    "heading-trailing-hashes": "## Heading ##",
    "list-dash": "- one\n- two\n- three",
    "list-star-plus": "* one\n+ two",
    "list-nested": "- one\n  - nested\n    - deeper\n- two",
    "list-tab-indent": "\t- tabbed",
    "list-empty-item": "- \n-  \n-x",
    "list-inline": "- **bold** item with `code` and [link](https://x.org)",
    "list-numbered": "1. one\n2. two",
    "bold-line-start": "**Bold** at line start\n* *italic* item",
    "code-block": f"Before\n{FENCE}python\nprint('hi')\nx = 1 < 2 and 3 > 2\n{FENCE}\nAfter",
    "code-block-unclosed": f"Text\n{FENCE}python\nprint('streaming'",
    "code-block-empty": f"{FENCE}\n{FENCE}",
    "code-block-indented-fence": f"  {FENCE}\n  indented\n  {FENCE}",
    "code-block-markdown-inside": f"{FENCE}\n# not a heading\n- not a list\n**not bold**\n| a | b |\n{FENCE}",
    "code-block-twice": f"{FENCE}\na\n{FENCE}\n{FENCE}\nb\n{FENCE}",
    "code-block-blank-lines": f"{FENCE}\n\nline\n\n{FENCE}",
    "table": "| Name | Count |\n|------|------:|\n| a | 1 |\n| bb | 22 |",
    "table-bold-code": "| **Name** | `Count` |\n| :--- | ---: |\n| **a** | `1` |",
    "table-no-trailing-pipe": "| A | B\n|---|---\n| 1 | 2",
    "table-ragged": "| A | B | C |\n|---|---|---|\n| 1 |\n| 1 | 2 | 3 | 4 |",
    "table-only-rule": "|---|---|",
    "table-header-only": "| A | B |",
    "table-unicode-widths": "| Größe | Wert |\n|---|---|\n| ü | 日本語 |\n| 😀 | x |",
    "table-escapes": "| a<b | c&d |\n|---|---|\n| 'x' | \"y\" |",
    "table-double-pipes": "|| A | B ||\n|---|---|\n|| 1 | 2 ||",
    "table-empty-cells": "| A | | C |\n|---|---|---|\n| | 2 | |",
    "table-then-text": "| A |\n|---|\n| 1 |\nafter the table",
    "table-indented": "  | A | B |\n  |---|---|\n  | 1 | 2 |",
    "table-before-code": f"| A |\n|---|\n| 1 |\n{FENCE}\ncode\n{FENCE}",
    "table-in-code": f"{FENCE}\n| A |\n{FENCE}\n| B |",
    "table-pipe-text": "| not a table, a line starting with a pipe",
    "mixed-answer": (
        "## Result\n\nI found **3 samples**:\n\n| Sample | Amount |\n|---|---|\n| API-1 | 5 mg |\n| API-2 | 7 mg |\n\n"
        "Next steps:\n- check [the sample](https://eln.example.org/mydb/collections/1/samples/2)\n"
        "- run `instance.get_sample(2)`\n\n" + FENCE + "python\nfor s in samples:\n    print(s.name)\n" + FENCE + "\n\nDone."),
    "broken-tags": "<b>not bold</b> <a href=\"x\">y</a> </span> <tt>",
    "markup-entities": "&amp; &lt; &#x41; &unknown;",
    "ampersand-in-link": "[a&b](https://x.org/?a=1&b=2)",
    "unicode-whitespace": " - nbsp item\n# heading nbsp\n　- ideographic",
    "crlf": "line one\r\n- item\r\n**bold**\r\n",
    "long-line": "word " * 200,
    "bold-across-link": "**[a](https://x.org)**",
    "streaming-prefix-1": "Sure! Here is **the",
    "streaming-prefix-2": "| A | B |\n|---|",
    "streaming-prefix-3": "- item\n- ite",
}


def write_replay(app) -> None:
    """clip_answer() and replay_chunk() (go/internal/ui/replay) for a table of inputs."""
    texts = {
        "short": "short answer", "empty": "", "spaces": "   x   ",
        "exact": "a" * 2000, "one-over": "a" * 2001,
        "line-near": "a" * 1500 + "\n" + "b" * 1000,
        "line-far": "a" * 100 + "\n" + "b" * 2500,
        "no-line": "word " * 600,
        "unicode": "ü日" * 1500 + "\n" + "x" * 800,
        "trailing-space-cut": "a" * 1990 + "   " + "b" * 100,
    }
    clips = []
    for name, text in texts.items():
        for limit in (None, 100):
            clips.append({"name": name, "text": text, "limit": limit or 0, "clip": app.clip_answer(text, limit)})
    chunks = []
    for name, items in {
        "none": [],
        "one-long": [("assistant", "x" * 50000)],
        "many-notes": [("note", "n", "i", "dim")] * 200,
        "mixed": [("user", "u" * 3000, [], [])] * 3 + [("assistant", "a" * 4000)] * 4 + [("note", "n", "i", "dim")] * 10,
        "small": [("user", "hi", [], []), ("assistant", "ho")],
        "unicode": [("assistant", "日" * 1999)] * 8,
    }.items():
        chunks.append({"name": name, "items": [{"kind": i[0], "text": i[1]} for i in items],
                       "count": app.replay_chunk(items)})
    (OUT / "replay.json").write_text(json.dumps({"clips": clips, "chunks": chunks}, ensure_ascii=False, indent=1) + "\n",
                                     encoding="utf-8")


def main() -> None:
    import app  # noqa: E402  (needs the repo root on sys.path)
    import details_logic
    from gi.repository import GLib, Pango

    cases = []
    for name, text in CASES.items():
        markup = app.markdown_markup(text)
        checkable = details_logic.checkable_markup(markup)
        try:
            Pango.parse_markup(checkable, -1, "\0")
            valid = True
        except GLib.Error:
            valid = False
        cases.append({"name": name, "text": text, "markup": markup, "checkable": checkable, "valid": valid})
    OUT.mkdir(parents=True, exist_ok=True)
    write_replay(app)
    (OUT / "cases.json").write_text(json.dumps(cases, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    print(f"{len(cases)} cases written to {OUT}, {sum(not c['valid'] for c in cases)} invalid for Pango")


if __name__ == "__main__":
    main()
