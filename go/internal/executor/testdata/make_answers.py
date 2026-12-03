"""Dev tooling (never run by the Go tests): records what app.py's RequestCard._answer_text and
RequestCard.reject say, as answers.json for executor's tests.

    .venv/bin/python go/internal/executor/testdata/make_answers.py
"""
import json
import sys
from pathlib import Path
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[4]
# The Python app is gone (G9): its frozen copy (go/testdata/compat/python) holds app.py.
sys.path.insert(0, str(ROOT / "go" / "testdata" / "compat" / "python"))

import app  # noqa: E402

LONG = "x" * 25000
CASES = [
    # name, target, original, code, ok, stdout, error, result, outcome
    ("chemotion ok", "chemotion", "result = 1", "result = 1", True, "", "", {"a": [1, 2.5, "é"], "b": {}, "c": [], "d": None}, {"saved": ["chemotion_result_1.json"], "exchange": "/x"}),
    ("chemotion no result", "chemotion", "print(1)", "print(1)", True, "1\n", "", None, {}),
    ("chemotion edited", "chemotion", "result = 1", "result = 2", True, "", "", 2, {}),
    ("chemotion failed", "chemotion", "1/0", "1/0", False, "partial", "ZeroDivisionError: division by zero", None, {}),
    ("chemotion new kernel", "chemotion", "result = 'ü'", "result = 'ü'", True, "   \n", "", "ü", {"new_kernel": True}),
    ("chemotion exchanged", "chemotion", "c", "c", True, "", "", [1], {"saved": ["chemotion_result_2.json"], "uploaded": ["a.csv", "b.csv"], "downloaded": ["c.png"], "notes": ["big.bin was not sent to JupyterLab: larger than 50 MB."]}),
    ("jupyter ok value", "jupyter", "1+1", "1+1", True, "", "", "2", {"figures": ["figure_1.png"], "uploaded": ["in.csv"], "downloaded": ["out.csv"]}),
    ("jupyter ok none", "jupyter", "x=1", "x=1", True, "hi", "", None, {"new_kernel": True}),
    ("jupyter failed", "jupyter", "boom", "boom", False, "", "NameError: name 'boom' is not defined", None, {}),
    ("jupyter edited", "jupyter", "a", "b", True, "", "", "'b'", {}),
    ("job started", "job", "long()", "long()", True, "", "", None, {"job": "job-1a2b3c", "notebook_url": "http://j/lab/tree/x", "uploaded": ["in.csv"], "notes": ["note"]}),
    ("job failed", "job", "long()", "long()", False, "", "JupyterLab is not reachable", None, {}),
    ("long output", "chemotion", "c", "c", True, LONG, "", {"k": "v"}, {}),
    ("long error", "jupyter", "c", "c", False, "", LONG, None, {}),
]


def main() -> None:
    out = []
    for name, target, original, code, ok, stdout, error, result, outcome in CASES:
        card = SimpleNamespace(pending=SimpleNamespace(target=target, code=original))
        text = app.RequestCard._answer_text(card, code, ok, stdout, error, result, outcome)
        out.append({"name": name, "target": target, "original": original, "code": code, "ok": ok,
                    "stdout": stdout, "error": error, "result": result, "outcome": outcome, "expect": text})
    rejects = []
    for noun in ("code", "tool call", "change"):
        for reason in ("", "too risky"):
            card = SimpleNamespace(noun=noun, pending=None, state="waiting", answered=[])
            card.pending = SimpleNamespace(event=None, answer=lambda ok, text, c=card: c.answered.append((ok, text)))
            card._lock = lambda: None
            card._set_state = lambda *a: None
            app.RequestCard.reject(card, reason)
            rejects.append({"noun": noun, "reason": reason, "expect": card.answered[0][1]})
    Path(__file__).with_name("answers.json").write_text(
        json.dumps({"answers": out, "rejects": rejects}, ensure_ascii=False, indent=1), encoding="utf-8")


main()
