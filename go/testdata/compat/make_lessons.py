"""Compatibility fixtures for go/internal/lessons (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_lessons.py            # (re)write the fixture
    .venv/bin/python go/testdata/compat/make_lessons.py --check D  # verify what the Go test wrote

Writing uses the Python lessons.py with a throwaway state directory (and a hand-edited head)
and copies lessons.md to go/testdata/compat/lessons/. `--check D` reads
D/state/chem-assistent/lessons.md (written by Go's TestCompatWrite with CHEMASSISTENT_COMPAT_OUT=D).
"""
from __future__ import annotations

import os
import re
import stat
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
FIXTURES = HERE / "lessons"

HEAD = "My own notes {with braces} ä"
LESSONS = [
    ("sample-save-order", "chemotion_api", "Call save() before attach().\nSecond line – ü."),
    ("rdkit-import", "package", "Import Chem from rdkit."),
    ("sample-save-order", "chemotion_api", "Better: save() first \u2013 \u00fc."),  # replaces, moves to the end
]


def setup_env(state: Path) -> None:
    os.environ["XDG_STATE_HOME"] = str(state)
    os.environ["XDG_CONFIG_HOME"] = str(state / "config")
    sys.path.insert(0, str(PYTHON))


def generate() -> None:
    with tempfile.TemporaryDirectory() as tmp:
        setup_env(Path(tmp) / "state")
        import datetime

        import lessons

        # The fixture's header line is pinned (date and chemotionapi commit of the first recording), so a
        # regeneration reproduces the committed bytes.
        class _Date(datetime.date):
            @classmethod
            def today(cls):
                return cls(2026, 12, 1)

        lessons.date = _Date
        lessons.api_commit = lambda workspace=None: "65b38a2"
        lessons.LESSONS_FILE.parent.mkdir(parents=True)
        lessons.LESSONS_FILE.write_text(HEAD + "\n", encoding="utf-8")
        for key, topic, text in LESSONS:
            print(lessons.save_lesson(key, topic, text))
        FIXTURES.mkdir(parents=True, exist_ok=True)
        (FIXTURES / "lessons.md").write_bytes(lessons.LESSONS_FILE.read_bytes())
    print("written to", FIXTURES)


def check(out: Path) -> None:
    setup_env(out / "state")
    import lessons

    path = lessons.LESSONS_FILE
    assert path.is_file(), f"{path} missing"
    assert stat.S_IMODE(path.stat().st_mode) == 0o600, "mode"
    assert not path.with_name(path.name + ".tmp").exists()
    text = path.read_text(encoding="utf-8")
    head, entries = lessons.parse(text)
    assert head == HEAD, head
    assert [entry["key"] for entry in entries] == ["rdkit-import", "sample-save-order"], entries
    for entry in entries:
        assert re.match(r"## [a-z0-9-]+\n\*\d{4}-\d\d-\d\d · (chemotion_api|package)( · chemotionapi [0-9a-f]{7})?\*\n\n", entry["block"]), entry
    assert entries[1]["block"].endswith("Better: save() first \u2013 \u00fc."), entries[1]
    assert text.endswith("\n") and not text.endswith("\n\n")
    assert lessons.prompt_section() == text.strip()
    # Python goes on with the file Go wrote.
    assert "replaced" in lessons.save_lesson("rdkit-import", "package", "Changed.")
    assert [entry["key"] for entry in lessons.parse(lessons.read_text())[1]] == ["sample-save-order", "rdkit-import"]
    assert lessons.parse(lessons.read_text())[0] == HEAD
    assert lessons.remove_lesson("rdkit-import") == "Lesson rdkit-import removed."
    print("lessons: OK (Python reads and handles what Go wrote)")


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
