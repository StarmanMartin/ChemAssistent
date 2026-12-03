"""evals/run_eval.py and the agent's token counts, against the scripted AI.

The Chemotion side (setup, checks, cleanup) is a stand-in here, and the
assistant is the scripted fake program of tests/fake_headless.py (the
wrapper's protocol, see test_headless.py)."""
import csv
import importlib.util
import json
import subprocess
import sys
import threading
from pathlib import Path

import pytest

import agent as agent_module
from agent import Agent
from chemassistent import Config
import chemassistent.headless as headless

ROOT = Path(__file__).resolve().parent.parent
FAKE = Path(__file__).resolve().with_name("fake_headless.py")

spec = importlib.util.spec_from_file_location("run_eval", ROOT / "evals" / "run_eval.py")
run_eval = importlib.util.module_from_spec(spec)
sys.modules["run_eval"] = run_eval  # dataclasses looks the module up
spec.loader.exec_module(run_eval)

USAGE_1 = {"prompt_tokens": 1000, "completion_tokens": 50, "prompt_tokens_details": {"cached_tokens": 200},
           "completion_tokens_details": {"reasoning_tokens": 10}, "cost": 0.001}
USAGE_2 = {"prompt_tokens": 1200, "completion_tokens": 30, "cost": 0.0015}


@pytest.fixture
def config(fake_ai):
    return Config(url="http://example.invalid", user="test", password="test", ai_url=fake_ai.url, ai_model="test")


class Program:
    """The scripted headless program for run_eval (tests/fake_headless.py)."""

    def __init__(self, tmp_path, monkeypatch):
        self.command = [sys.executable, str(FAKE)]
        self.log_file = tmp_path / "received.jsonl"
        self.script_file = tmp_path / "script.json"
        monkeypatch.setenv("FAKE_HEADLESS_LOG", str(self.log_file))
        monkeypatch.setenv("FAKE_HEADLESS_SCRIPT", str(self.script_file))
        self.script()

    def script(self, *entries):
        self.script_file.write_text(json.dumps(list(entries)))
        Path(str(self.script_file) + ".pos").unlink(missing_ok=True)

    def received(self, method):
        if not self.log_file.exists():
            return []
        lines = [json.loads(line)["line"] for line in self.log_file.read_text().splitlines()]
        return [m for m in lines if m.get("method") == method]


@pytest.fixture
def program(tmp_path, monkeypatch):
    monkeypatch.delenv(headless.PROGRAM_ENV, raising=False)
    made = Program(tmp_path, monkeypatch)
    monkeypatch.setattr(run_eval, "headless_program", lambda explicit: made.command)
    return made


def options(program, **kwargs):
    return run_eval.Options(program=program.command, **kwargs)


class FakeChemotion:
    """run_eval.Chemotion: answers setup/check code by what it starts with."""

    def __init__(self, check=True):
        self.check = check
        self.codes: list[tuple[str, dict]] = []
        self.deleted_since = None

    def run(self, code, variables):
        self.codes.append((code, dict(variables)))
        if code.startswith("SETUP"):
            return {"ok": True, "result": {"label": f"{variables['run']}-x"}}
        return {"ok": True, "result": self.check, "stdout": ""}

    def snapshot(self, variables):
        return {"sample": [1, 2]}

    def delete_new(self, before, variables):
        self.deleted_since = before
        return {"deleted": {"sample": [3]}, "problems": []}


TASK = {"id": "count", "setup": "SETUP", "prompt": "Count the samples labelled {setup.label} in {collection}.",
        "expect": {"answer_regex": r"(?<!\d)3(?!\d)", "answer_contains": ["samples"], "check": "CHECK"}}


def entry(final="There are 3 samples.", **more):
    """One scripted prompt: a snippet the evals approve, then the answer; two
    requests' usage in the program's usage-entry format."""
    return {"calls": [{"purpose": "Count", "code": "result = 3", "answer": "Ran.\n\nresult = 3"}],
            "usage": [run_eval_usage(USAGE_1, 1.5), run_eval_usage(USAGE_2, 0.5)], "answer": final, **more}


def run_eval_usage(usage, seconds):
    return agent_module.usage_entry("test", seconds, usage)


def test_agent_records_usage_per_request(fake_ai, config):
    fake_ai.script_next({"content": "hi", "usage": USAGE_1}, {"content": "again"})
    agent = Agent(config, "system", lambda *a: "", lambda *a: None)
    agent.send("hello")
    agent.send("more")
    assert fake_ai.requests[0]["stream_options"] == {"include_usage": True}
    first, second = agent.usage
    assert (first["input_tokens"], first["output_tokens"], first["cached_tokens"], first["reasoning_tokens"],
            first["cost"], first["model"]) == (1000, 50, 200, 10, 0.001, "test")
    assert second["input_tokens"] is None  # the server reported none
    total = agent_module.usage_total(agent.usage)
    assert (total["requests"], total["input_tokens"], total["output_tokens"], total["cost"]) == (2, 1000, 50, 0.001)
    assert agent_module.usage_total([])["input_tokens"] is None


def test_agent_drops_stream_options_a_server_refuses(fake_ai, config):
    fake_ai.script_next({"status": 400, "message": "Unrecognized request argument: stream_options"},
                        {"content": "hi"}, {"content": "again"})
    agent = Agent(config, "system", lambda *a: "", lambda *a: None)
    agent.send("hello")
    agent.send("more")
    assert agent.messages[-1]["content"] == "again"
    assert "stream_options" in fake_ai.requests[0]
    assert "stream_options" not in fake_ai.requests[1] and "stream_options" not in fake_ai.requests[2]


def test_plain_answer_usage(fake_ai, config):
    fake_ai.script_next({"content": "hi", "plain": True, "usage": USAGE_2})
    agent = Agent(config, "system", lambda *a: "", lambda *a: None)
    agent.send("hello")
    assert agent.usage[0]["input_tokens"] == 1200


def test_run_task_records_everything(program, config):
    program.script(entry())
    chemotion = FakeChemotion()
    record = run_eval.run_task(config, TASK, "test", 1, chemotion, options(program, collection="/Evals"))
    assert record["success"], record["reasons"]
    tag = record["run_tag"]
    assert record["prompts"] == [f"Count the samples labelled {tag}-x in /Evals."]
    assert record["answer"] == "There are 3 samples."
    tokens = record["tokens"]
    assert (tokens["requests"], tokens["input_tokens"], tokens["output_tokens"], tokens["cached_tokens"],
            tokens["cost"], tokens["seconds"]) == (2, 2200, 80, 200, 0.0025, 2.0)
    assert len(record["requests"]) == 2 and record["seconds"] >= 0
    assert record["tool_calls"] == {"execute_python": 1} and record["tool_rounds"] == 1
    (execution,) = record["executions"]
    assert set(execution) == {"target", "purpose", "code", "seconds", "ran", "ok", "answer"}
    assert execution["ok"] and execution["ran"] and execution["code"] == "result = 3"
    assert execution["target"] == "chemotion" and execution["purpose"] == "Count"
    assert record["executions_failed"] == 0 and record["executions_rejected"] == 0
    assert [c["ok"] for c in record["checks"]] == [True, True, True]
    assert record["release"] == "v401.1.1" and record["headless_version"] == "fake-0.0"
    # The check code saw the answer and the setup result; cleanup since the snapshot.
    check_variables = chemotion.codes[-1][1]
    assert check_variables["answer"] == "There are 3 samples." and check_variables["setup"] == {"label": f"{tag}-x"}
    assert chemotion.deleted_since == {"sample": [1, 2]}
    assert record["cleanup"]["deleted"] == {"sample": [3]}
    assert record["transcript"][0] == {"role": "user", "content": record["prompts"][0]}
    assert record["transcript"][-1] == {"role": "assistant", "content": "There are 3 samples."}
    # no cached answers: LiteLLM's switch goes in every request; bugs are reported by default
    (conversation,) = program.received("new_conversation")
    assert conversation["params"]["extra_body"] == {"cache": {"no-cache": True}}
    assert "task `count`" in conversation["params"]["report_origin"]
    (start,) = program.received("start")
    assert start["params"]["config"]["ai_model"] == "test" and start["params"]["report_bugs"] is True


def test_run_task_failure_reasons(program, config):
    program.script(entry(final="I found four."))
    record = run_eval.run_task(config, TASK, "test", 1, FakeChemotion(check="amount 0.1 g"), options(program))
    assert not record["success"]
    assert record["reasons"] == ["answer contains 'samples'", r"answer matches /(?<!\d)3(?!\d)/",
                                 "check code: amount 0.1 g"]


def test_run_task_rejected_snippets_and_ai_errors(program, config):
    program.script(entry(final="Could not run it."),
                   {"error": {"kind": "agent", "message": "overloaded"}})
    task = {"id": "t", "prompt": "Do it."}
    record = run_eval.run_task(config, task, "test", 1, None, options(program, approve="none"))
    assert record["success"]  # no expectations
    assert record["executions_rejected"] == 1 and not record["executions"][0]["ran"]

    record = run_eval.run_task(config, task, "test", 2, None, options(program))
    assert not record["success"] and "overloaded" in record["error"] and record["reasons"] == [record["error"]]
    assert record["tokens"]["requests"] == 0

    record = run_eval.run_task(config, TASK, "test", 3, None, options(program))
    assert "needs Chemotion" in record["error"]


def test_run_task_readonly_approval_uses_the_programs_check(program, config):
    program.script({"calls": [{"purpose": "r", "code": "result = 1", "read_only": True},
                              {"purpose": "w", "code": "sample.save()", "read_only": False}], "answer": "done"})
    record = run_eval.run_task(config, {"id": "t", "prompt": "Do it."}, "test", 1, None,
                               options(program, approve="readonly"))
    assert [(e["code"], e["ran"]) for e in record["executions"]] == [("result = 1", True), ("sample.save()", False)]
    assert record["executions_rejected"] == 1


def test_run_task_timeout(program, config):
    program.script({"wait_cancel": True})
    record = run_eval.run_task(config, {"id": "t", "prompt": "x", "timeout_s": 1}, "test", 1, None, options(program))
    assert record["timed_out"] and not record["success"] and record["error"] == "timed out after 1 s"
    assert program.received("cancel")


def test_run_task_survives_a_crashing_program(program, config):
    program.script({"crash": True})
    record = run_eval.run_task(config, {"id": "t", "prompt": "x"}, "test", 1, None, options(program))
    assert not record["success"] and "exit code 3" in record["error"]
    assert record["tokens"]["requests"] == 0 and record["executions"] == []


def test_answer_checks_normalize():
    checks = run_eval.answer_checks({"answer_contains": ["c8h10n4o2"], "answer_regex": ["194[.,]1"],
                                     "answer_not_contains": ["error"]}, "Caffeine is C₈H₁₀N₄O₂, 194.19 g/mol")
    assert [c["ok"] for c in checks] == [True, True, True]


def test_fill_and_load_tasks(tmp_path):
    assert run_eval.fill("{run} {collection} {setup.a} {other}",
                         {"run": "r", "collection": "/c", "setup": {"a": 1}}) == "r /c 1 {other}"
    with pytest.raises(ValueError, match="no key 'b'"):
        run_eval.fill("{setup.b}", {"run": "r", "collection": "/c", "setup": {}})
    path = tmp_path / "tasks.json"
    path.write_text(json.dumps({"collection": "/X", "tasks": [{"id": "a", "prompt": "p"},
                                                              {"id": "b", "prompt": ["p1", "p2"]}]}))
    settings, tasks = run_eval.load_tasks(path, ["b"])
    assert settings == {"collection": "/X"} and [t["id"] for t in tasks] == ["b"]
    with pytest.raises(ValueError, match="unknown task ids"):
        run_eval.load_tasks(path, ["c"])
    path.write_text(json.dumps({"tasks": [{"id": "a", "prompt": "p", "expect": {"answer_is": "x"}}]}))
    with pytest.raises(ValueError, match="unknown expect keys"):
        run_eval.load_tasks(path)


def test_shipped_tasks_load():
    settings, tasks = run_eval.load_tasks(run_eval.DEFAULT_TASKS)
    assert settings["collection"] and len(tasks) >= 4
    for task in tasks:
        compile(task.get("setup") or "", task["id"], "exec")
        compile((task.get("expect") or {}).get("check") or "", task["id"], "exec")


def test_main_writes_results(program, config, tmp_path, monkeypatch):
    tasks = tmp_path / "tasks.json"
    tasks.write_text(json.dumps({"tasks": [{"id": "hello", "prompt": "Say hi.",
                                            "expect": {"answer_contains": ["hi"]}}]}))
    def usage(raw):
        return run_eval_usage(raw, 0.2)

    program.script({"answer": "hi", "usage": usage(USAGE_1)}, {"answer": "nope", "usage": usage(USAGE_2)},
                   {"answer": "hi there", "usage": usage(USAGE_2)}, {"answer": "hi", "usage": usage(USAGE_1)})
    monkeypatch.setattr(run_eval, "build_config", lambda args: config)
    monkeypatch.setattr(run_eval, "_git_commit", lambda: "abc123")
    out = tmp_path / "out"
    code = run_eval.main(["--model", "m1,m2", "--runs", "2", "--tasks", str(tasks), "--out", str(out),
                          "--no-chemotion", "--headless-bin", "ignored-by-the-fixture"])
    assert code == 1  # one run failed
    data = json.loads((out / "results.json").read_text())
    assert [(r["model"], r["run"], r["success"]) for r in data["runs"]] == [
        ("m1", 1, True), ("m1", 2, False), ("m2", 1, True), ("m2", 2, True)]
    assert [m["params"]["config"]["ai_model"] for m in program.received("start")] == ["m1", "m1", "m2", "m2"]
    m1 = data["summary"]["m1"]["overall"]
    assert (m1["runs"], m1["passed"], m1["success_rate"], m1["pass_at_n"], m1["pass_all_n"]) == (2, 1, 0.5, 1.0, 0.0)
    assert m1["input_tokens_total"] == 2200 and m1["output_tokens"]["mean"] == 40
    meta = data["meta"]
    assert meta["runs"] == 2 and meta["models"] == ["m1", "m2"] and "system_prompt" in meta
    assert meta["headless_version"] == "fake-0.0" and meta["chemotionapi"] == "v401.1.1"
    assert meta["extra_body"] == {"cache": {"no-cache": True}}
    rows = list(csv.DictReader((out / "runs.csv").open()))
    assert len(rows) == 4 and rows[0]["input_tokens"] == "1000" and rows[1]["success"] == "False"
    summary = (out / "summary.md").read_text()
    assert "| m1 | hello | 1/2 | 50% |" in summary and "pass@2" in summary


def test_results_format_keys(program, config):
    """results.json's run records keep the keys of the in-process version."""
    program.script(entry())
    record = run_eval.run_task(config, TASK, "test", 1, FakeChemotion(), options(program, collection="/Evals"))
    assert {"task", "model", "run", "run_tag", "started", "success", "reasons", "error", "timed_out", "setup",
            "prompts", "answers", "answer", "seconds", "tokens", "requests", "tool_calls", "tool_rounds",
            "bug_reports", "executions", "executions_failed", "executions_rejected", "checks", "cleanup",
            "transcript"} <= set(record)
    assert set(record["tokens"]) == {"requests", "seconds", "input_tokens", "output_tokens", "cached_tokens",
                                     "reasoning_tokens", "cost"}


def test_headless_program_lookup(tmp_path, monkeypatch):
    monkeypatch.delenv(headless.PROGRAM_ENV, raising=False)
    binary = tmp_path / "prog"
    binary.write_text("")
    assert run_eval.headless_program(str(binary)) == [str(binary)]
    with pytest.raises(SystemExit, match="not a file"):
        run_eval.headless_program(str(tmp_path / "gone"))
    monkeypatch.setenv(headless.PROGRAM_ENV, str(binary))
    assert run_eval.headless_program(None) == [str(binary)]
    monkeypatch.delenv(headless.PROGRAM_ENV)
    monkeypatch.setattr(run_eval.shutil, "which", lambda name: None)
    with pytest.raises(SystemExit) as error:
        run_eval.headless_program(None)
    assert "--headless-bin" in str(error.value) and "go build" in str(error.value)


def test_headless_program_is_built_with_go(tmp_path, monkeypatch):
    monkeypatch.delenv(headless.PROGRAM_ENV, raising=False)
    monkeypatch.setattr(run_eval.shutil, "which", lambda name: "/usr/bin/go")
    monkeypatch.setattr(run_eval.tempfile, "mkdtemp", lambda prefix: str(tmp_path))
    monkeypatch.setattr(run_eval.atexit, "register", lambda *a: None)
    calls = []

    def build(command, **kwargs):
        calls.append((command, kwargs))
        return subprocess.CompletedProcess(command, 0, "", "")

    monkeypatch.setattr(run_eval.subprocess, "run", build)
    (binary,) = run_eval.headless_program(None)
    (command, kwargs), = calls
    assert command == ["/usr/bin/go", "build", "-o", binary, "./go/cmd/chem-assistent-headless"]
    assert binary == str(tmp_path / headless.PROGRAM_NAME) and kwargs["cwd"] == ROOT
    monkeypatch.setattr(run_eval.subprocess, "run", lambda c, **k: subprocess.CompletedProcess(c, 1, "", "boom"))
    with pytest.raises(SystemExit, match="boom"):
        run_eval.headless_program(None)


def test_task_attachments(tmp_path):
    (tmp_path / "assets").mkdir()
    (tmp_path / "assets" / "page.pdf").write_bytes(b"%PDF-1.4")
    tasks = tmp_path / "tasks.json"
    tasks.write_text(json.dumps({"tasks": [{"id": "t", "prompt": "p", "attachments": ["assets/page.pdf"]}]}),
                     encoding="utf-8")
    _, loaded = run_eval.load_tasks(tasks)
    assert loaded[0]["attachments"] == [str((tmp_path / "assets" / "page.pdf").resolve())]

    tasks.write_text(json.dumps({"tasks": [{"id": "t", "prompt": "p", "attachments": ["gone.pdf"]}]}),
                     encoding="utf-8")
    with pytest.raises(ValueError, match="attachment not found"):
        run_eval.load_tasks(tasks)
    tasks.write_text(json.dumps({"tasks": [{"id": "t", "prompt": "p", "attachments": "x.pdf"}]}), encoding="utf-8")
    with pytest.raises(ValueError, match="list of paths"):
        run_eval.load_tasks(tasks)

    # The shipped task's PDF is there and its structure is only drawn.
    _, shipped = run_eval.load_tasks(ROOT / "evals" / "tasks.json", ["paper-structure"])
    import documents
    text = "\n".join(documents.pdf_lines(Path(shipped[0]["attachments"][0])))
    assert "Compound 3b" in text and "C8H8BrO2" in text and "bromo" not in text.lower()


def test_run_task_reports_chemotion_api_bugs(program, config):
    program.script(entry(tool_calls=[{
        "name": "report_api_bug", "arguments": {"title": "get_samples ignores per_page", "description": "Steps"},
        "answer": "Issue #7 created: https://github.com/x/y/issues/7."}]))
    record = run_eval.run_task(dataclasses_replace(config, github_token="ghp_x"), TASK, "test", 1, FakeChemotion(),
                               options(program, collection="/Evals"))
    assert record["bug_reports"] == [{"title": "get_samples ignores per_page",
                                      "answer": "Issue #7 created: https://github.com/x/y/issues/7."}]
    (start,) = program.received("start")
    assert start["params"]["report_bugs"] is True and start["params"]["config"]["github_token"] == "ghp_x"


def test_run_task_without_bug_reports(program, config):
    program.script(entry())
    record = run_eval.run_task(config, TASK, "test", 1, FakeChemotion(), options(program, report_bugs=False))
    assert record["bug_reports"] == []
    assert program.received("start")[0]["params"]["report_bugs"] is False


def test_github_token_for_the_reports(monkeypatch):
    monkeypatch.setattr(run_eval, "read_raw_config", lambda: {"ai_url": "http://ai", "github_token": "ghp_saved"})
    monkeypatch.setattr(run_eval, "load_config", lambda **kwargs: (_ for _ in ()).throw(ValueError("incomplete")))
    monkeypatch.delenv("GITHUB_TOKEN", raising=False)
    args = run_eval.parse_args(["--model", "m", "--no-chemotion"])
    assert args.no_report_bugs is False
    assert run_eval.build_config(args).github_token == "ghp_saved"
    monkeypatch.setenv("GITHUB_TOKEN", "ghp_env")
    assert run_eval.build_config(args).github_token == "ghp_env"


def dataclasses_replace(config, **changes):
    import dataclasses

    return dataclasses.replace(config, **changes)


def test_file_checks(tmp_path):
    (tmp_path / "figure_1.png").write_bytes(b"x")
    checks = run_eval.file_checks({"files": ["*.png", "inventory.csv"]}, str(tmp_path))
    assert [(c["check"], c["ok"], c["detail"]) for c in checks] == [
        ("exchange has *.png", True, "figure_1.png"), ("exchange has inventory.csv", False, "")]
    assert not run_eval.file_checks({"files": ["*.png"]}, "")[0]["ok"]  # no exchange folder


def test_jupyter_tasks_need_jupyter(program, config, tmp_path, monkeypatch):
    """Without --jupyter the tasks marked "jupyter" are skipped; run_task
    refuses them without an exchange folder."""
    tasks = tmp_path / "tasks.json"
    tasks.write_text(json.dumps({"tasks": [
        {"id": "plain", "prompt": "Say hi.", "expect": {"answer_contains": ["hi"]}},
        {"id": "jl", "jupyter": True, "prompt": "Plot.", "expect": {"files": ["*.png"]}}]}))
    program.script({"answer": "hi"})
    monkeypatch.setattr(run_eval, "build_config", lambda args: config)
    monkeypatch.setattr(run_eval, "_git_commit", lambda: "abc123")
    out = tmp_path / "out"
    assert run_eval.main(["--model", "m", "--tasks", str(tasks), "--out", str(out), "--no-chemotion"]) == 0
    assert [r["task"] for r in json.loads((out / "results.json").read_text())["runs"]] == ["plain"]
    record = run_eval.run_task(config, {"id": "jl", "jupyter": True, "prompt": "Plot.", "expect": {}}, "m", 1,
                               None, options(program))
    assert "needs JupyterLab" in record["error"]


def test_jupyter_task_gets_an_exchange_folder(program, tmp_path):
    jupyter = Config(url="u", user="", password="", jupyter_url="http://jl:8888", jupyter_token="t")
    task = {"id": "jl", "jupyter": True, "prompt": "Plot.", "expect": {"files": ["*.png"]}}
    record = run_eval.run_task(jupyter, task, "m", 1, None, options(program, exchange_dir=tmp_path / "ex"))
    assert record["exchange"].startswith(str((tmp_path / "ex" / f"jl_{record['run_tag']}").resolve()))
    assert [c["ok"] for c in record["checks"]] == [False]  # no figure there


def test_chemotion_runs_code_in_the_programs_kernel(program, config):
    chemotion = run_eval.Chemotion(config, program=program.command)
    outcome = chemotion.run("result = 1", {"run": "r", "collection": "/c", "setup": {}, "answer": ""})
    assert outcome["ok"] and outcome["result"]["code"].endswith("result = 1")
    assert outcome["result"]["code"].startswith("_vars = variables")  # the prelude
    assert outcome["result"]["variables"]["run"] == "r"
    chemotion.close()
    assert chemotion.run("1", {})["ok"]  # started again


def test_jupyter_option(monkeypatch):
    base = Config(url="", user="", password="", jupyter_url="http://saved:8888", jupyter_token="s")
    assert run_eval._with_jupyter(base, None).jupyter_url == ""
    assert run_eval._with_jupyter(base, "saved").jupyter_url == "http://saved:8888"
    chosen = run_eval._with_jupyter(base, "http://host:8899/lab?token=abc")
    assert (chosen.jupyter_url, chosen.jupyter_token) == ("http://host:8899", "abc")
    monkeypatch.delenv("JUPYTER_TOKEN", raising=False)
    with pytest.raises(SystemExit):
        run_eval._with_jupyter(base, "http://host:8899")
