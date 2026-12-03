"""Compatibility fixtures for go/internal/ui/resultview (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_results.py

Writes go/testdata/compat/results/results.json: what app.py's cell_text(), result_widget() (the tables, texts
and section titles it makes, in order), json.dumps(indent=2) ("Copy JSON") and agent.clip() answer for a set of
JSON documents; the Go tests (go/internal/ui/resultview) must give the same. Importing app needs GTK
(PyGObject); nothing is shown.
"""
from __future__ import annotations

import json
import os
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
OUT = HERE / "results"

os.environ.setdefault("XDG_STATE_HOME", tempfile.mkdtemp())
os.environ.setdefault("XDG_CONFIG_HOME", tempfile.mkdtemp())
sys.path.insert(0, str(PYTHON))

import app  # noqa: E402
import agent  # noqa: E402
from gi.repository import Gtk  # noqa: E402

DOCS = [
    '{"url": "http://x/a", "name": "Ethanol", "short_label": "API-1", "tags": ["a", "b"]}',
    '[{"id": 1, "name": "A", "url": "http://x/1"}, {"id": 2, "name": "B", "url": "http://x/2", "extra": null}]',
    '[{"id": 1, "name": "A"}, {"id": 2, "name": "B"}]',
    '[{"a": 1}, {"b": 2.5}, {"a": true, "c": [1, 2], "d": {"k": "v"}}]',
    '[{"k0":0,"k1":1,"k2":2,"k3":3,"k4":4,"k5":5,"k6":6,"k7":7,"k8":8,"k9":9,"k10":10,"k11":11},{"k12":12,"k13":13,"url":"u"}]',
    '{"a": 1, "b": "text", "c": null, "d": false}',
    '{"samples": [{"id": 1, "url": "http://x/s1"}], "reactions": [{"id": 2}], "count": 3}',
    '{"samples": [], "reactions": [1, 2, 3], "note": "x"}',
    '{"only": {"nested": {"deep": [1, {"a": 2}]}}}',
    '{"empty_list": [], "empty_dict": {}, "n": 1}',
    '[1, 2, 3]',
    '["a  b\\n c", "x", null, true, 2.0, 1e5, 1e16, 1e-5, 0.1, 123456789012345678901234567890]',
    '[1, [2], 3]',
    '[1, {"a": 2}]',
    '[]',
    '{}',
    '"plain text\\nwith lines"',
    '""',
    '42',
    '3.14',
    '-0.0',
    'true',
    '[[1, 2], [3, 4]]',
    '{"a": 1, "a": 2, "b": 3}',
    '[{"a": 1, "a": 2}]',
    '{"url": 5, "x": [1]}',
    '{"url": "", "x": 1}',
    '[{"url": "http://x", "name": "long ' + "word " * 60 + '"}]',
    '[{"name": "Ünïcode ✓ \\u0001 tab\\t", "v": {"é": "\\"q\\" \\\\ /"}}]',
    '[{"a": "x"}, 5]',
    '{"list": [{"a": 1}, {"a": 2}], "dict": {"x": 1, "y": [1, 2]}, "n": null}',
]

CLIPS = [("x" * 20, 10), ("x" * 5, 10), ("é" * 12, 10), ("abc", 3), ("abcd", 3), ("", 0), ("ab", 0)]


def record(doc: str) -> dict:
    events: list = []

    def table(columns, rows, urls=None):
        events.append({"kind": "table", "columns": list(columns), "rows": [list(r) for r in rows],
                       "urls": list(urls or [""] * len(rows))})
        return Gtk.Label()

    def text(value, css="request-output"):
        events.append({"kind": "text", "text": value})
        return Gtk.Label()

    def title(value, css=None, wrap=True, selectable=False):
        events.append({"kind": "title", "text": value})
        return Gtk.Label()

    real = (app.table_widget, app.text_block, app.label)
    app.table_widget, app.text_block, app.label = table, text, title
    try:
        app.result_widget(json.loads(doc))
    finally:
        app.table_widget, app.text_block, app.label = real
    value = json.loads(doc)
    return {"doc": doc, "events": events, "copy": json.dumps(value, ensure_ascii=False, indent=2),
            "cells": cells(value)}


def cells(value) -> list[str]:
    """cell_text of the value itself and of its items (lists/dicts)."""
    out = [app.cell_text(value)]
    items = value.values() if isinstance(value, dict) else value if isinstance(value, list) else []
    out += [app.cell_text(item) for item in items]
    return out


def main() -> None:
    OUT.mkdir(parents=True, exist_ok=True)
    data = {
        "results": [record(doc) for doc in DOCS],
        "clips": [{"text": text, "limit": limit, "want": agent.clip(text, limit)} for text, limit in CLIPS],
        "constants": {"MAX_TABLE_COLUMNS": app.MAX_TABLE_COLUMNS, "MAX_CELL_CHARS": app.MAX_CELL_CHARS,
                      "MAX_IMAGE_WIDTH": app.MAX_IMAGE_WIDTH, "MAX_RESULT_TABS": app.MAX_RESULT_TABS,
                      "LINK_SECTIONS": list(app.LINK_SECTIONS)},
    }
    (OUT / "results.json").write_text(json.dumps(data, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
    print(f"{len(data['results'])} results, {len(data['clips'])} clips -> {OUT / 'results.json'}")


main()
