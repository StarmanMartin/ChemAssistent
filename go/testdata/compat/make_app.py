"""Compatibility fixtures for go/internal/app (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_app.py

Writes go/testdata/compat/app/replay.json: what app.py's replay_items(), replay_chunk(), clip_answer() and
result_links() answer for a set of inputs; the Go tests (go/internal/app/compat_test.go) must give the same.
Importing app needs GTK (PyGObject); nothing is shown.
"""
from __future__ import annotations

import json
import os
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
OUT = HERE / "app"

os.environ.setdefault("XDG_STATE_HOME", tempfile.mkdtemp())
os.environ.setdefault("XDG_CONFIG_HOME", tempfile.mkdtemp())
sys.path.insert(0, str(PYTHON))

import app  # noqa: E402
import agent  # noqa: E402
import workspace  # noqa: E402
from jobs import REPORT_HEADER, USER_TEXT  # noqa: E402


def call(name: str, arguments, call_id: str = "c") -> dict:
    return {"id": call_id, "type": "function",
            "function": {"name": name, "arguments": arguments if isinstance(arguments, str) else json.dumps(arguments)}}


def conversation(*messages) -> list[dict]:
    return list(messages)


def message_cases() -> dict[str, list[dict]]:
    sel = workspace.selection_note(['sample API-12 "Benzaldehyde" (sample id 345 in collection "A/B")',
                                    'collection "A" (id 3)'])
    return {
        "plain": conversation({"role": "user", "content": "Hello"}, {"role": "assistant", "content": "Hi there"}),
        "blank_answer": conversation({"role": "user", "content": "x"}, {"role": "assistant", "content": "  \n"},
                                     {"role": "assistant", "content": None}),
        "attachments": conversation(
            {"role": "user", "content": "Look" + agent.ATTACHMENT_NOTE + "- /tmp/x.csv (text file, 1 kB)\n"
                                         "- /home/me/My Folder (2)/ (folder, 3 files)\n- C:\\data\\a.pdf (PDF, 2 pages)\n"}),
        "selection": conversation(
            {"role": "user", "content": "Compare these" + sel + agent.ATTACHMENT_NOTE + "- /tmp/x.csv (text file, 1 kB)"},
            {"role": "assistant", "content": "Done."}, {"role": "user", "content": "Thanks"}),
        "selection_only": conversation({"role": "user", "content": "Compare" + sel}),
        "images": conversation(
            {"role": "user", "content": "Look at the scheme"},
            {"role": "assistant", "content": None, "tool_calls": [call("view_page", {"path": "/a/paper.pdf", "page": 2})]},
            {"role": "tool", "tool_call_id": "c", "content": "Page 2 of 3 ..."},
            {"role": "user", "content": [{"type": "text", "text": agent.IMAGES_NOTE},
                                         {"type": "image_url", "image_url": {"url": "data:image/png;base64,AA"}}]},
            {"role": "user", "content": agent.IMAGES_NOTE + "\n[The image of page 2 of /a/paper.pdf was shown]"},
            {"role": "assistant", "content": "It shows 8a."}),
        "list_content": conversation({"role": "user", "content": [{"type": "text", "text": "part one"},
                                                                  {"type": "text", "text": "part two"}]}),
        "stopped": conversation({"role": "user", "content": "go"}, {"role": "user", "content": agent.STOPPED_NOTE}),
        "reports": conversation(
            {"role": "user", "content": REPORT_HEADER + "Job job-1 finished: A\nlines\nmore" + app.REPORT_SEPARATOR
                                        + "Job job-2 failed: B\nx"},
            {"role": "user", "content": REPORT_HEADER + "Job job-3 cancelled" + USER_TEXT + "what now?"},
            {"role": "user", "content": REPORT_HEADER + "Job job-4 done" + USER_TEXT + "see"
                                        + agent.ATTACHMENT_NOTE + "- /tmp/y.txt (text file, 1 B)"}),
        "tools": conversation(
            {"role": "assistant", "content": "I will look.", "tool_calls": [
                call("execute_python", {"purpose": "Create a sample", "code": "x"}),
                call("execute_python", {"code": "x"}),
                call("execute_jupyter", {"purpose": "Plot", "code": "x"}),
                call("start_jupyter_job", {"purpose": "Long", "code": "x"}),
                call("read_file", {"path": "CHEMOTION_API.md"}),
                call("grep", {"pattern": "Sample", "path": "src"}),
                call("grep", {"pattern": "Sample"}),
                call("list_files", {"path": "."}),
                call("view_page", {"path": "/a/p.pdf", "page": 3, "region": "top"}),
                call("save_lesson", {"key": "k", "topic": "t", "text": "x"}),
                call("report_api_bug", {"title": "T", "description": "d"}),
                call("jupyter_jobs", {}),
                call("unknown_tool", {"a": 1}),
                call("read_file", "not json"),
                call("read_file", "[1, 2]"),
                call("read_file", ""),
            ]}),
        "tool_only": conversation({"role": "assistant", "content": None, "tool_calls": [call("list_files", {})]}),
        "unicode": conversation({"role": "user", "content": "Größe π → 😀"}, {"role": "assistant", "content": "Ja – ok"}),
    }


def chunk_specs() -> dict[str, list[tuple[str, int]]]:
    """(kind, characters) per item; Go builds the items from them."""
    def items(spec):
        return list(spec)

    return {
        "empty": [],
        "one_huge": items([("assistant", 50000)]),
        "small": items([("user", 10), ("assistant", 20), ("note", 0)] * 3),
        "many_notes": items([("note", 0)] * 100),
        "many_short": items([("user", 5)] * 200),
        "over_chars": items([("assistant", 4000)] * 6),
        "mixed": items([("user", 3000), ("note", 0), ("assistant", 2500), ("assistant", 100), ("note", 0)] * 5),
        "exactly_limit": items([("assistant", 2000)] * 5 + [("assistant", 1)]),
    }


def clip_cases() -> list[dict]:
    texts = {
        "short": "short text",
        "padded": "  \n" + "a" * 1000 + "\n  ",
        "long_no_newline": "a" * 3000,
        "newline_near": "a" * 1500 + "\n" + "b" * 2000,
        "newline_far": "a" * 100 + "\n" + "b" * 3000,
        "newline_at_half": "a" * 1000 + "\n" + "b" * 3000,
        "trailing_space_cut": "a" * 1990 + "   " + "b" * 500,
        "unicode": "ä" * 2500,
        "lines": "\n".join(f"line {i}" for i in range(600)),
    }
    out = []
    for name, text in texts.items():
        for limit in (None, 200):
            out.append({"name": name, "text": text, "limit": limit, "expect": app.clip_answer(text, limit)})
    return out


def link_cases() -> dict[str, object]:
    return {
        "elements": [{"id": 1, "short_label": "API-1", "name": "EtOH", "url": "http://eln/s/1", "element_type": "sample"},
                     {"url": "http://eln/s/2"}, {"name": "x", "url": "http://eln/s/3", "children": [{"url": "http://eln/s/4", "label": "L"}]}],
        "same_parts": {"short_label": "A", "name": "A", "label": "A", "url": "http://u"},
        "numbers": {"short_label": 7, "name": 0, "url": "http://u", "nested": {"deep": [{"url": "http://v", "name": "N"}]}},
        "empty_url": {"url": "", "name": "x", "inner": {"url": "http://w"}},
        "non_string_url": {"url": 5, "name": "x"},
        "scalars": [1, "a", None, True],
        "none": None,
        "order": {"a": {"url": "http://1"}, "url": "http://0", "b": [{"url": "http://2"}]},
    }


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    messages = message_cases()
    replay = {name: {"messages": msgs, "items": [list(item) for item in app.replay_items(msgs)]}
              for name, msgs in messages.items()}
    def build(spec):
        return [("x" * size if kind != "note" else "n",) and ((kind, "x" * size) if kind != "note" else ("note", "n", "i", "c"))
                for kind, size in spec]

    # replay_chunk([]) is never called by the app (an empty list has no chunk): Go gives 0.
    chunks = {name: {"spec": [list(x) for x in spec], "count": app.replay_chunk(build(spec)) if spec else 0}
              for name, spec in chunk_specs().items()}
    links = {name: {"value": value, "links": app.result_links(value)} for name, value in link_cases().items()}
    data = {"replay": replay, "chunks": chunks, "clip": clip_cases(), "links": links,
            "constants": {"REPLAY_CHARS": app.REPLAY_CHARS, "REPLAY_ITEMS": app.REPLAY_ITEMS,
                          "REPLAY_MESSAGE_CHARS": app.REPLAY_MESSAGE_CHARS, "MAX_RESULT_TABS": app.MAX_RESULT_TABS,
                          "REPORT_SEPARATOR": app.REPORT_SEPARATOR}}
    (OUT / "replay.json").write_text(json.dumps(data, indent=1, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"wrote {OUT / 'replay.json'}")


if __name__ == "__main__":
    main()
