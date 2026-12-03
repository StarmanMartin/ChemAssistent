"""Compatibility fixtures for go/internal/history (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_history.py            # (re)write the fixtures
    .venv/bin/python go/testdata/compat/make_history.py --check D  # verify what the Go test wrote

Writing uses the Python history.py with a throwaway state directory and copies the
result to go/testdata/compat/history/. `--check D` reads D/state/chem-assistent/history/*.json
(written by Go's TestCompatWrite with CHEMASSISTENT_COMPAT_OUT=D) with the Python code.
"""
from __future__ import annotations

import json
import os
import shutil
import stat
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
FIXTURES = HERE / "history"

ID = "20260101-120000-abc123"
MESSAGES = [
    {"role": "user", "content": "Zeig mir die Proben äöü – \U0001f9ea\nzweite Zeile"},
    {"role": "assistant", "content": None, "reasoning_content": "denke",
     "tool_calls": [{"id": "call_1", "type": "function",
                     "function": {"name": "execute_python", "arguments": "{\"code\": \"print(1)\"}"}}]},
    {"role": "tool", "tool_call_id": "call_1", "content": "ran\n1"},
    {"role": "assistant", "content": "Fertig: <b>&</b> \"quoted\" \\ backslash"},
]
ROOTS = ["/tmp/attached.csv", "/home/x/Paper ü.pdf"]
TITLE = "  Proben   anzeigen – \U0001f9ea "


def setup_env(state: Path) -> None:
    os.environ["XDG_STATE_HOME"] = str(state)
    os.environ["XDG_CONFIG_HOME"] = str(state / "config")
    sys.path.insert(0, str(PYTHON))


def generate() -> None:
    with tempfile.TemporaryDirectory() as tmp:
        setup_env(Path(tmp) / "state")
        import history

        history.save(ID, TITLE, "alias.complex-local", MESSAGES, ROOTS, agent="claude", session="sess-1")
        FIXTURES.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(history.HISTORY_DIR / f"{ID}.json", FIXTURES / f"{ID}.json")
    # An older file without agent/session (from before they existed), written by hand.
    legacy = {"title": "Old one", "model": "m", "created": 1700000000.5, "updated": 1700000100.25,
              "messages": [{"role": "user", "content": "hi"}], "roots": []}
    (FIXTURES / "20240101-000000-000000.json").write_text(json.dumps(legacy, indent=2) + "\n", encoding="utf-8")
    print("written to", FIXTURES)


def check(out: Path) -> None:
    setup_env(out / "state")
    import history

    files = sorted(history.HISTORY_DIR.glob("*.json"))
    assert files, f"no history file in {history.HISTORY_DIR}"
    for path in files:
        assert stat.S_IMODE(path.stat().st_mode) == 0o600, f"{path}: mode"
        text = path.read_text(encoding="utf-8")
        assert text.endswith("}\n") and '\n  "title": ' in text, f"{path}: not indent=2 + newline"
        assert not path.with_name(path.name + ".tmp").exists()
    data = history.load(ID)
    assert data is not None, "history.load failed"
    assert data["title"] == "Proben anzeigen – \U0001f9ea", data["title"]
    assert data["model"] == "alias.complex-local"
    assert data["messages"] == MESSAGES, data["messages"]
    assert data["roots"] == ROOTS and data["agent"] == "claude" and data["session"] == "sess-1"
    assert isinstance(data["created"], (int, float)) and isinstance(data["updated"], (int, float))
    entries = history.entries()
    assert [entry.id for entry in entries][0] == ID, entries
    assert entries[0].title == data["title"] and entries[0].model == "alias.complex-local"
    # Python can go on with the conversation: created stays, updated moves.
    created = data["created"]
    history.save(ID, "Again", "m2", data["messages"], data["roots"], agent="api")
    again = history.load(ID)
    assert again["created"] == created and again["title"] == "Again" and again["messages"] == MESSAGES
    # The exchange/downloads folders Go made go with the conversation.
    for folder in (history.exchange_dir(ID), history.downloads_dir(ID)):
        assert folder.is_dir(), f"{folder} missing"
    history.delete(ID)
    assert history.load(ID) is None
    for folder in (history.exchange_dir(ID), history.downloads_dir(ID)):
        assert not folder.exists(), f"{folder} not removed by Python's delete"
    print("history: OK (Python reads and handles what Go wrote)")


def main(argv: list[str]) -> int:
    if len(argv) == 3 and argv[1] == "--check":
        check(Path(argv[2]))
    elif len(argv) == 1:
        generate()
    else:
        print(__doc__)
        return 2
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
