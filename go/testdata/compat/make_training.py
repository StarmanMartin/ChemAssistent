"""Compatibility fixtures for go/internal/training (dev tooling, never run by the app or by Go).

    .venv/bin/python go/testdata/compat/make_training.py            # (re)write the fixtures
    .venv/bin/python go/testdata/compat/make_training.py --check D  # verify what the Go test wrote

Writing uses the Python training.py with throwaway folders: records of many kinds of conversations
go to go/testdata/compat/training/records/ and what `training.export()` makes of them (several option
sets) to go/testdata/compat/training/expected/<variant>/. The code check of the Go export is a stub
that rejects the snippets listed in BAD_CODE (the ones ast.parse rejects here).

`--check D`: D/state/chem-assistent/training/ holds the records Go wrote (Record() of what Go read from
the fixtures, plus the unreadable files copied as they are) and D/export_<variant>/ Go's exports. Python
loads every record, compares it with the fixture and exports the folder itself; both exports must equal
the Go one and the expected one.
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
FIXTURES = HERE / "training"

FX = "/fx"  # the paths the exports scrub
TOKEN = "tok-123456"
PRIVATE = {"url": "https://eln.kit.edu", "user": "martin"}
RAW = {"junk", "old", "weird"}  # unreadable files the Go test copies as they are
BAD_CODE = ["def (:", "x = = 1"]
TODAY = "2026-01-01"
VARIANTS = {
    "default": {"private": PRIVATE, "redact": [TOKEN, "ab"]},
    "recovery": {"recovery": True, "include_reasoning": True},
    "split": {"split": (0.5, 0.25, 0.25)},
}


def load_modules(tmp: Path):
    os.environ["XDG_STATE_HOME"] = str(tmp / "xdg-state")
    os.environ["XDG_CONFIG_HOME"] = str(tmp / "xdg-config")
    os.environ["HOME"] = f"{FX}/home"
    sys.path.insert(0, str(PYTHON))
    import agent
    import training

    class FixedDate:
        @staticmethod
        def today():
            import datetime
            return datetime.date.fromisoformat(TODAY)

    training.TRAINING_DIR = tmp / "training"
    training.STATE_DIR = Path(f"{FX}/state")
    training.WORKSPACE_DIR = Path(f"{FX}/app/workspace")
    training.SKILLS_DIR = Path(f"{FX}/app/skills")
    training.date = FixedDate
    return agent, training


# --- the conversations -------------------------------------------------------------

def build(agent, training) -> None:
    def call(cid, code="print(1)", name="execute_python", **extra):
        args = {"purpose": "p", "code": code, **extra}
        return {"id": cid, "type": "function", "function": {"name": name, "arguments": json.dumps(args)}}

    def assistant(*calls, content=None, **extra):
        message = {"role": "assistant", "content": content, **extra}
        if calls:
            message["tool_calls"] = list(calls)
        return message

    def tool(cid, text=agent.RAN_TEXT):
        return {"role": "tool", "tool_call_id": cid, "content": text}

    def user(text):
        return {"role": "user", "content": text}

    def event(cid, decision="run", ok=True, original="print(1)", executed=None, tool_name="execute_python"):
        ev = training.new_event(cid, tool_name, "chemotion", "p", original)
        return training.decide(ev, decision, executed_code=original if executed is None else executed,
                               ok=None if decision in ("rejected", "abandoned") else ok,
                               error="" if ok else "boom", duration_s=0.5)

    def rec(cid, messages, events=(), ratings=None, turns=("done",), meta=None):
        training.record(cid, messages=[{"role": "system", "content": "SYS {braces} ä"}] + messages,
                        tools=[{"type": "function", "function": {"name": "execute_python"}}],
                        events={e["call_id"]: e for e in events}, ratings=ratings or {},
                        turns=[{"outcome": t, "at": 1.0} for t in turns], meta=meta or {"agent": "api"})

    def simple(cid, code="print(1)"):
        rec(cid, [user("hi " + cid), assistant(call("t1", code), content="ok"), tool("t1"), assistant(content="done")],
            [event("t1", original=code)])

    simple("simple-1")
    for n in range(12):
        simple(f"bulk-{n:02d}", f"print({n})")

    note = f"{training.EDITED_PREFIX}print(2)\n```"
    rec("edited", [user("q"), assistant(call("t1", "print(1)", extra=1)), tool("t1", note + "\n\n" + agent.RAN_TEXT),
                   assistant(content="fin ü")],
        [event("t1", "edited", original="print(1)", executed="print(2)")])
    rec("edited-nonmatching-note", [user("q"), assistant(call("t1", "a = 1")),
                                    tool("t1", "The user edited the code before running it. This code ran:\n```python\nb = 2\n```\n\n" + agent.RAN_TEXT),
                                    assistant(content="ok")],
        [event("t1", "edited", original="a = 1", executed="b = 2")])
    rec("fixed", [user("q"), assistant(call("t1", "bad = 1")), tool("t1", agent.FAILED_TEXT + "\nNameError"),
                  assistant(call("t2", "good = 1")), tool("t2", agent.RAN_TEXT + "\n\n" + agent.LESSON_REMINDER),
                  assistant(content="ok")],
        [event("t1", ok=False, original="bad = 1"), event("t2", original="good = 1")])
    rec("rejected-then-ok", [user("q"), assistant(call("t1", "a = 1"), call("t2", "b = 2"), content="two"),
                             tool("t1", "The user rejected"), tool("t2"), assistant(call("t3", "a = 1")), tool("t3"),
                             assistant(content="ok")],
        [event("t1", "rejected", original="a = 1"), event("t2", original="b = 2"), event("t3", original="a = 1")])
    rec("unresolved-late", [user("one"), assistant(content="a1"), user("two"), assistant(call("t1", "x = 1")),
                            tool("t1", agent.FAILED_TEXT), assistant(content="giving up")],
        [event("t1", ok=False, original="x = 1")], turns=("done", "done"))
    rec("unresolved-only", [user("two"), assistant(call("t1", "y = 1")), tool("t1", agent.FAILED_TEXT)],
        [event("t1", "rejected", original="y = 1")])
    rec("other-tool", [user("q"), assistant(call("t1", "x = 1")), tool("t1", agent.FAILED_TEXT),
                       assistant(call("t2", "y = 1", name="execute_jupyter")), tool("t2"), assistant(content="z")],
        [event("t1", ok=False, original="x = 1"), event("t2", original="y = 1", tool_name="execute_jupyter")])
    rec("abandoned", [user("one"), assistant(content="a1"), user("two"), assistant(call("t1", "x = 1")),
                      tool("t1", "stopped"), assistant(content="end")],
        [event("t1", "abandoned")], turns=("done", "done"))
    rec("syntax", [user("q"), assistant(call("t1", "def (:")), tool("t1"), assistant(content="x")],
        [event("t1", original="def (:")])
    rec("bad-args", [user("q"), assistant({"id": "t1", "type": "function", "function": {"name": "read_file", "arguments": "{oops"}}),
                     tool("t1"), assistant(content="x")])
    rec("magic", [user("q"), assistant(call("t1", "%matplotlib inline\nx = 1", name="execute_jupyter")), tool("t1"),
                  assistant(content="x")], [event("t1", original="x", tool_name="execute_jupyter")])
    same = [user("same question"), assistant(call("t1", "z = 1")), tool("t1"), assistant(content="r")]
    rec("dup-a", list(same), [event("t1", original="z = 1")])
    rec("dup-b", list(same), [event("t1", original="z = 1")])
    rec("ratings", [user("q"), assistant(content="good one"), user("q2"), assistant(content="bad one"),
                    user("q3"), assistant(content="cut")], ratings={2: 1, 4: -1, 6: 1}, turns=("done", "done", "error"))
    rec("reasoning", [user("q"), assistant(call("t1", "print(1)"), content="x", reasoning_content="think", _extra="z"),
                      tool("t1", agent.RAN_TEXT + "\n\n" + agent.LESSON_REMINDER),
                      {"role": "user", "content": [{"type": "text", "text": "hi", "_source": {"a": 1}}]},
                      assistant(content="end", reasoning_content="more")],
        [event("t1", original="print(1)")], turns=("done", "done"))
    rec("scrub", [user(f"use https://eln.kit.edu as martin ({TOKEN}) mail a.b@kit.edu ab martinez"),
                  assistant(call("t1", f"print('{FX}/home/x {FX}/app/workspace/w')")),
                  tool("t1", f"{FX}/state/y {TOKEN} eln.kit.edu ELN.KIT.EDU {FX}/app/skills/z"), assistant(content="done")],
        [event("t1", original="print('x')")], meta={"agent": "api", "who": "martin@kit.edu", "n": 3, "f": 1.5})
    rec("empty", [])
    rec("running", [user("q"), assistant(content="a")], turns=("error",))
    rec("nooutcome", [user("q")], turns=())
    rec("weird-content", [user("q"), assistant(content=None), {"role": "user", "content": [{"type": "text", "text": "t"}, {"type": "image"}]},
                          assistant(content="a")], turns=("done", "done"))
    d = training.TRAINING_DIR
    (d / "junk.json").write_text("{nope", encoding="utf-8")
    (d / "old.json").write_text(json.dumps({"version": 99}), encoding="utf-8")
    (d / "weird.json").write_text(json.dumps(
        {"version": 1, "messages": [{"role": "user", "content": 5}, "str"], "turns": [{"outcome": "done"}]}), encoding="utf-8")


def run_export(training, out: Path, options: dict):
    options = dict(options)
    if "split" in options:
        options["split"] = tuple(options["split"])
    summary = training.export(out, **options)
    return summary


def summary_json(summary) -> dict:
    return {"conversations": summary.conversations, "used": summary.used, "skipped": summary.skipped,
            "sft": summary.sft, "preference": summary.preference, "kto": summary.kto,
            "replacements": summary.replacements, "redacted": summary.redacted, "text": summary.text()}


def patch_ast(training):
    """Python's own check, but with the same verdict as Go's stub on these fixtures (ast.parse says so)."""
    for code in BAD_CODE:
        try:
            compile(code, "<x>", "exec")
        except SyntaxError:
            continue
        raise SystemExit(f"{code!r} parses: fix BAD_CODE")


def generate() -> None:
    with tempfile.TemporaryDirectory() as tmp:
        agent, training = load_modules(Path(tmp))
        patch_ast(training)
        build(agent, training)
        shutil.rmtree(FIXTURES, ignore_errors=True)
        (FIXTURES / "records").mkdir(parents=True)
        for path in sorted(training.TRAINING_DIR.glob("*.json")):
            shutil.copy(path, FIXTURES / "records" / path.name)
        for name, options in VARIANTS.items():
            out = FIXTURES / "expected" / name
            summary = run_export(training, out, options)
            (out / "summary.json").write_text(json.dumps(summary_json(summary), indent=2, sort_keys=True) + "\n", encoding="utf-8")
            print(name, summary.text())
    print("written to", FIXTURES)


def read_jsonl(path: Path):
    return [json.loads(line) for line in path.read_text(encoding="utf-8").splitlines()]


def same_export(a: Path, b: Path, what: str) -> None:
    for name in ("sft", "preference", "kto", "meta"):
        assert read_jsonl(a / f"{name}.jsonl") == read_jsonl(b / f"{name}.jsonl"), f"{what}: {name}.jsonl differs"
    assert (a / "README.md").read_text(encoding="utf-8") == (b / "README.md").read_text(encoding="utf-8"), f"{what}: README"
    assert json.loads((a / "summary.json").read_text()) == json.loads((b / "summary.json").read_text()), f"{what}: summary"


def check(out: Path) -> None:
    agent, training = load_modules(out)
    patch_ast(training)
    training.TRAINING_DIR = out / "state" / "chem-assistent" / "training"
    written = sorted(training.TRAINING_DIR.glob("*.json"))
    fixtures = sorted((FIXTURES / "records").glob("*.json"))
    assert [p.name for p in written] == [p.name for p in fixtures], "the record files differ"
    loaded = 0
    for path, fixture in zip(written, fixtures):
        assert not path.with_name(path.name + ".tmp").exists()
        if fixture.stem in RAW:
            assert path.read_bytes() == fixture.read_bytes(), f"{path.name} must be copied as it is"
            continue
        want = json.loads(fixture.read_text(encoding="utf-8"))
        assert stat.S_IMODE(path.stat().st_mode) == 0o600, "mode"
        assert path.read_text(encoding="utf-8").endswith("}\n")
        data = training.load(path.stem)
        assert data is not None, path.name
        for key in ("version", "id", "messages", "tools", "events", "turns", "meta"):
            assert data[key] == want[key], (path.name, key)
        assert data["ratings"] == {int(k): v for k, v in want["ratings"].items()}, (path.name, "ratings")
        assert data["created"] > 0 and data["updated"] >= data["created"]
        loaded += 1
    assert loaded >= 20, loaded
    for name, options in VARIANTS.items():
        mine = out / f"python_export_{name}"
        summary = run_export(training, mine, options)
        (mine / "summary.json").write_text(json.dumps(summary_json(summary), indent=2, sort_keys=True), encoding="utf-8")
        same_export(mine, out / f"export_{name}", f"{name}: Python export of the Go-written records vs Go's export")
        same_export(mine, FIXTURES / "expected" / name, f"{name}: Python export of the Go-written records vs the fixture")
    # Python goes on with a record Go wrote.
    data = training.load("simple-1")
    training.record("simple-1", messages=data["messages"], tools=data["tools"], events=data["events"],
                    ratings={2: 1}, turns=data["turns"], meta=data["meta"])
    assert training.load("simple-1")["created"] == data["created"]
    print("training: OK (Python reads the records Go wrote; the exports are equal)")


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
