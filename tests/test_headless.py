"""The headless wrapper (headless.py) against a scripted stand-in for the Go
program (tests/fake_headless.py), which speaks the protocol of
dev/g8/design.md. The real program has its own tests in go/.

conftest.py makes `chemassistent` this source tree; test_package_imports
runs the package's own imports in a subprocess with a throwaway home."""
import gc
import json
import os
import subprocess
import sys
import threading
import time
import warnings
from pathlib import Path

import pytest

import chemassistent.headless as headless
from chemassistent import AgentError, ChemAssistent, ChemotionVersionWarning, Config

ROOT = Path(__file__).resolve().parent.parent
FAKE = Path(__file__).resolve().with_name("fake_headless.py")


class Fake:
    """The fake program's command, its script and what it received."""

    def __init__(self, tmp_path: Path, monkeypatch) -> None:
        self.command = [sys.executable, str(FAKE)]
        self.log_file = tmp_path / "received.jsonl"
        self.script_file = tmp_path / "script.json"
        monkeypatch.setenv("FAKE_HEADLESS_LOG", str(self.log_file))
        monkeypatch.setenv("FAKE_HEADLESS_SCRIPT", str(self.script_file))
        self.script([])

    def script(self, entries: list[dict]) -> None:
        self.script_file.write_text(json.dumps(entries))
        Path(str(self.script_file) + ".pos").unlink(missing_ok=True)

    def received(self, method: str | None = None) -> list[dict]:
        if not self.log_file.exists():
            return []
        lines = [json.loads(line)["line"] for line in self.log_file.read_text().splitlines()]
        return [m for m in lines if method is None or m.get("method") == method]

    def pids(self) -> set[int]:
        return {json.loads(line)["pid"] for line in self.log_file.read_text().splitlines()}


@pytest.fixture
def fake(tmp_path, monkeypatch) -> Fake:
    monkeypatch.delenv(headless.PROGRAM_ENV, raising=False)
    return Fake(tmp_path, monkeypatch)


@pytest.fixture
def config():
    return Config(url="http://example.invalid", user="test", password="pw", chemotion_token="chemtoken_x",
                  ai_url="http://ai.invalid", ai_token="aitoken", ai_model="test")


@pytest.fixture
def assistant(fake, config):
    made = []

    def make(**kwargs):
        kwargs.setdefault("program", fake.command)
        kwargs.setdefault("check_version", False)
        made.append(ChemAssistent(config, **kwargs))
        return made[-1]

    yield make
    for item in made:
        item.close()


def alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except OSError:
        return False
    return True


def wait_gone(pid: int, seconds: float = 10) -> bool:
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        if not alive(pid):
            return True
        time.sleep(0.05)
    return False


def test_conversations_and_followup(assistant, fake):
    conversations = assistant()
    first = conversations.conversations.new_conversation()
    other = conversations.conversations.new_conversation()
    assert first.id != other.id
    assert first.prompt("hello") == "echo: hello (attachments: 0)"
    assert first.prompt("again") == "echo: again (attachments: 0)"
    assert [m["content"] for m in first.messages] == [
        "hello", "echo: hello (attachments: 0)", "again", "echo: again (attachments: 0)"]
    assert other.messages == []  # independent
    assert len(first.usage) == 2 and first.usage[0]["input_tokens"] == 10
    prompts = fake.received("prompt")
    assert [p["params"]["conversation"] for p in prompts] == [first.id, first.id]


def test_start_sends_config_and_options(assistant, fake, config, tmp_path):
    assistant(report_bugs=True, jupyter=False, api_tag="v312.0.1", workspace=tmp_path)
    (start,) = fake.received("start")
    params = start["params"]
    assert params["report_bugs"] is True and params["api_tag"] == "v312.0.1" and params["check_version"] is False
    assert params["workspace"] == str(tmp_path.resolve()) and params["exchange_dir"] is None
    sent = params["config"]
    assert (sent["url"], sent["user"], sent["password"], sent["chemotion_token"]) == (
        "http://example.invalid", "test", "pw", "chemtoken_x")
    assert (sent["agent"], sent["ai_url"], sent["ai_token"], sent["ai_model"]) == (
        "api", "http://ai.invalid", "aitoken", "test")
    # public issues only on request, never the saved conversations
    assert sent["developer_mode"] is True and sent["history_access"] is False


def test_saved_settings_are_the_programs(fake):
    ChemAssistent("", program=fake.command, check_version=False).close()
    assert fake.received("start")[0]["params"]["config"] is None


def test_config_must_be_a_config(fake):
    with pytest.raises(TypeError):
        ChemAssistent({"url": "x"}, program=fake.command)
    with pytest.raises(ValueError, match="OpenAI-compatible"):
        ChemAssistent(Config(url="u", user="", password="", agent="claude"), program=fake.command)
    assert not fake.log_file.exists()  # no program was started for it


def test_code_is_rejected_without_approve(assistant, fake):
    fake.script([{"calls": [{"purpose": "read", "code": "instance.delete()"}]}])
    conv = assistant().conversations.new_conversation()
    conv.prompt("go")
    approval = fake.received("approve")
    assert [a["params"]["ok"] for a in approval] == [False]
    assert "not approved" in conv.messages[2]["content"]


def test_approve_both_ways_and_arguments(assistant, fake):
    fake.script([{"calls": [{"purpose": "read", "code": "result = 1", "read_only": True},
                            {"purpose": "write", "code": "sample.save()", "target": "jupyter"}]}])
    seen = []

    def approve(purpose, code, read_only=False, target=""):
        seen.append((purpose, code, read_only, target))
        return read_only  # reads yes, writes no

    conv = assistant(approve=approve).conversations.new_conversation()
    conv.prompt("go")
    assert seen == [("read", "result = 1", True, "chemotion"), ("write", "sample.save()", False, "jupyter")]
    assert [a["params"]["ok"] for a in fake.received("approve")] == [True, False]
    assert [m["content"] for m in conv.messages if m["role"] == "tool"][1].startswith("Not run")


def test_approve_with_two_arguments_only_and_failures(assistant, fake):
    fake.script([{"calls": [{"purpose": "a", "code": "1"}, {"purpose": "b", "code": "2"},
                            {"purpose": "c", "code": "3"}]}])
    seen = []

    def approve(purpose, code):
        seen.append(purpose)
        if purpose == "b":
            raise RuntimeError("the approval function broke")
        return purpose == "a" or "yes"  # only True counts

    assistant(approve=approve).conversations.new_conversation().prompt("go")
    assert seen == ["a", "b", "c"]
    assert [a["params"]["ok"] for a in fake.received("approve")] == [True, False, False]


def test_execution_events(assistant, fake):
    fake.script([{"calls": [{"purpose": "read", "code": "result = 3", "answer": "Ran. result = 3"}]}])
    everything, mine = [], []
    conv = assistant(approve=lambda *a: True, on_execution=everything.append).conversations.new_conversation(
        on_execution=mine.append)
    conv.prompt("go")
    (event,) = mine
    assert event == everything[0] and event["conversation"] == conv.id
    assert (event["target"], event["purpose"], event["code"], event["ran"], event["ok"], event["answer"]) == (
        "chemotion", "read", "result = 3", True, True, "Ran. result = 3")


def test_new_conversation_options(assistant, fake):
    assistant().conversations.new_conversation(extra_body={"cache": {"no-cache": True}}, report_origin="evals")
    params = fake.received("new_conversation")[0]["params"]
    assert params == {"extra_body": {"cache": {"no-cache": True}}, "report_origin": "evals",
                      "subagents": True}


def test_error_kinds(assistant, fake):
    fake.script([{"error": {"kind": "agent", "message": "overloaded"}},
                 {"error": {"kind": "jupyter", "message": "needs JupyterLab"}},
                 {"error": {"kind": "internal", "message": "bug"}}])
    conv = assistant().conversations.new_conversation()
    with pytest.raises(AgentError, match="overloaded"):
        conv.prompt("a")
    with pytest.raises(ValueError, match="needs JupyterLab"):
        conv.prompt("b")
    with pytest.raises(headless.HeadlessError, match="internal: bug"):
        conv.prompt("c")
    assert conv.prompt("d").startswith("echo: d")  # still usable


@pytest.mark.parametrize("kind", ["config", "jupyter"])
def test_start_errors_are_value_errors(fake, config, monkeypatch, kind):
    monkeypatch.setenv("FAKE_HEADLESS_START_ERROR", json.dumps({"kind": kind, "message": "no good"}))
    with pytest.raises(ValueError, match="no good"):
        ChemAssistent(config, program=fake.command)
    (pid,) = fake.pids()
    assert wait_gone(pid)  # the failed start does not leave a program


def test_cancel_stops_the_prompt(assistant, fake):
    fake.script([{"wait_cancel": True}])
    conv = assistant().conversations.new_conversation()
    outcome = []

    def prompt():
        try:
            conv.prompt("long")
        except BaseException as exc:
            outcome.append(exc)

    thread = threading.Thread(target=prompt)
    thread.start()
    time.sleep(0.5)
    with pytest.raises(RuntimeError, match="already processing"):
        conv.prompt("second")
    conv.cancel()
    thread.join(10)
    assert len(outcome) == 1 and isinstance(outcome[0], AgentError) and "stopped" in str(outcome[0])
    assert conv.prompt("again").startswith("echo: again")


def test_keyboard_interrupt_cancels_and_stays_usable(assistant, fake, monkeypatch):
    fake.script([{"wait_cancel": True}])
    conv = assistant().conversations.new_conversation()
    real_wait = headless._Program.wait
    calls = []

    def interrupted(waiting, timeout=None):
        calls.append(timeout)
        if len(calls) == 1:
            raise KeyboardInterrupt
        return real_wait(waiting, timeout)

    monkeypatch.setattr(headless._Program, "wait", staticmethod(interrupted))
    with pytest.raises(KeyboardInterrupt):
        conv.prompt("long")
    assert calls == [None, headless.INTERRUPT_WAIT_S]
    assert len(fake.received("cancel")) == 1
    monkeypatch.setattr(headless._Program, "wait", staticmethod(real_wait))
    assert conv.prompt("again").startswith("echo: again")


def test_attachments(assistant, fake, tmp_path):
    (tmp_path / "paper.txt").write_text("x")
    conv = assistant().conversations.new_conversation()
    assert conv.prompt("read", [tmp_path / "paper.txt"]).endswith("(attachments: 1)")
    assert fake.received("prompt")[0]["params"]["attachments"] == [str((tmp_path / "paper.txt").resolve())]
    assert conv.prompt("read", str(tmp_path)).endswith("(attachments: 1)")
    with pytest.raises(FileNotFoundError):
        conv.prompt("read", [tmp_path / "gone.pdf"])
    with pytest.raises(TypeError):
        conv.prompt("read", [3])
    with pytest.raises(TypeError):
        conv.prompt(3)


def test_run_code(assistant, fake):
    outcome = assistant().run_code("result = variables['a']", {"a": 1}, timeout_s=30)
    assert outcome["ok"] and outcome["result"] == {"code": "result = variables['a']", "variables": {"a": 1}}
    assert fake.received("run_code")[0]["params"]["timeout_s"] == 30


def test_jupyter_exchange_folder(fake, config, tmp_path):
    with pytest.raises(ValueError, match="needs a JupyterLab"):
        ChemAssistent(config, jupyter=True, program=fake.command)
    jupyter = Config(url="u", user="", password="", jupyter_url="http://jl:8888", jupyter_token="t")
    with ChemAssistent(jupyter, jupyter=True, exchange_dir=tmp_path / "ex", program=fake.command,
                       check_version=False) as made:
        conv = made.conversations.new_conversation()
        assert conv.exchange is not None and conv.exchange.parent == (tmp_path / "ex").resolve()
        assert conv.exchange.is_dir() and conv.notebook_url == ""
        assert fake.received("start")[-1]["params"]["exchange_dir"] == str((tmp_path / "ex").resolve())
        assert fake.received("start")[-1]["params"]["jupyter"] is True


def test_close_conversation_and_assistant(assistant, fake):
    made = assistant()
    conv = made.conversations.new_conversation()
    conv.close()
    conv.close()  # once
    assert [c["params"]["conversation"] for c in fake.received("close")] == [conv.id]
    (pid,) = fake.pids()
    made.close()
    assert wait_gone(pid)
    made.close()  # idempotent
    with pytest.raises(headless.HeadlessError):
        conv.prompt("after")


def test_program_ends_when_garbage_collected(fake, config):
    made = ChemAssistent(config, program=fake.command, check_version=False)
    (pid,) = fake.pids()
    del made
    gc.collect()
    assert wait_gone(pid)


def test_program_crash_shows_stderr(assistant, fake):
    fake.script([{"crash": True}])
    conv = assistant().conversations.new_conversation()
    with pytest.raises(headless.HeadlessError) as error:
        conv.prompt("go")
    message = str(error.value)
    assert "exit code 3" in message and "the fake program was told to crash" in message
    with pytest.raises(headless.HeadlessError, match="exit code 3"):
        conv.prompt("again")  # a dead program stays dead, with the same reason


def test_program_that_does_not_start(tmp_path, config):
    with pytest.raises(headless.HeadlessError, match="Could not start"):
        ChemAssistent(config, program=tmp_path / "missing")
    script = tmp_path / "exits.py"
    script.write_text("import sys; sys.stderr.write('no libc\\n'); sys.exit(7)")
    with pytest.raises(headless.HeadlessError, match="(?s)exit code 7.*no libc"):
        ChemAssistent(config, program=[sys.executable, str(script)])


def test_program_lookup_order(tmp_path, monkeypatch):
    for name in ("explicit", "env", "path", "home"):
        (tmp_path / name).mkdir()
    program = headless.PROGRAM_NAME
    for name in ("env", "path"):
        (tmp_path / name / program).write_text("")
        (tmp_path / name / program).chmod(0o755)
    installed = tmp_path / "home" / ".local" / "share" / "chem-assistent-go" / program
    installed.parent.mkdir(parents=True)
    installed.write_text("")
    monkeypatch.setattr(headless, "installed_program", lambda: installed)
    monkeypatch.setenv("PATH", str(tmp_path / "path"))
    monkeypatch.setenv(headless.PROGRAM_ENV, str(tmp_path / "env" / program))
    assert headless.find_program(tmp_path / "explicit" / "x") == [str(tmp_path / "explicit" / "x")]
    assert headless.find_program() == [str(tmp_path / "env" / program)]
    monkeypatch.delenv(headless.PROGRAM_ENV)
    assert headless.find_program() == [str(tmp_path / "path" / program)]
    monkeypatch.setenv("PATH", str(tmp_path / "nothing"))
    assert headless.find_program() == [str(installed)]
    installed.unlink()
    with pytest.raises(headless.HeadlessError) as error:
        headless.find_program()
    assert headless.PROGRAM_ENV in str(error.value) and str(installed) in str(error.value)
    monkeypatch.setenv(headless.PROGRAM_ENV, str(tmp_path / "gone"))
    with pytest.raises(headless.HeadlessError, match="not a file"):
        headless.find_program()


def test_installed_program_location(monkeypatch):
    monkeypatch.setattr(headless, "WINDOWS", False)
    assert headless.installed_program() == Path.home() / ".local/share/chem-assistent-go" / headless.PROGRAM_NAME
    monkeypatch.setattr(headless, "WINDOWS", True)
    monkeypatch.setenv("LOCALAPPDATA", "/local")
    assert headless.installed_program() == Path("/local/ChemAssistentGo") / headless.PROGRAM_NAME


def test_api_path_is_deprecated_and_ignored(assistant, fake, tmp_path):
    with pytest.warns(DeprecationWarning, match="api_path"):
        assistant(api_path=tmp_path)
    assert "api_path" not in json.dumps(fake.received("start"))


def test_version_warning_from_the_program(fake, config, monkeypatch):
    monkeypatch.setenv("FAKE_HEADLESS_WARNING", 'chemotion_api v312 for ELN 4.0.1: pip install "x"')
    with pytest.warns(ChemotionVersionWarning, match="ELN 4.0.1") as record:
        made = ChemAssistent(config, program=fake.command)
    assert made.version_warning.startswith("chemotion_api v312") and made.release == "v401.1.1" and made.chemotion_tools is None
    assert record[0].filename == __file__  # points at the caller
    made.close()
    assert headless.version_warning(config, program=fake.command).startswith("chemotion_api v312")
    assert fake.received("start")[-1]["params"]["check_version"] is True
    assert fake.received("start")[-1]["params"]["check_only"] is True  # no JupyterLab or install needed
    # check_version=False: no check, no warning
    with warnings.catch_warnings():
        warnings.simplefilter("error")
        ChemAssistent(config, program=fake.command, check_version=False).close()


def test_matching_version_stays_quiet(fake, config, recwarn):
    ChemAssistent(config, program=fake.command).close()
    assert not [w for w in recwarn if issubclass(w.category, ChemotionVersionWarning)]


DRIVER = """
import importlib.util, sys
from pathlib import Path
root = Path(sys.argv[1])
spec = importlib.util.spec_from_file_location("chemassistent", root / "__init__.py",
                                              submodule_search_locations=[str(root)])
package = importlib.util.module_from_spec(spec)
sys.modules["chemassistent"] = package
spec.loader.exec_module(package)
import chemassistent.config
for name in ("config", "agent", "chemotion_api", "chemotion_runner", "chemassistent.agent",
             "chemassistent.chemotion_runner"):
    assert name not in sys.modules, f"{name} was imported"
config = package.Config(url="http://127.0.0.1:1", user="u", password="p", ai_url="http://ai", ai_model="test")
with package.ChemAssistent(config, approve=lambda *a: True, program=[sys.executable, sys.argv[2]]) as made:
    print(made.conversations.new_conversation().prompt("go"))
"""


def test_package_imports(tmp_path):
    """The package's relative imports without agent.py and the runner, with a
    planted chemotion_api.py in the caller's cwd that must stay unused."""
    home, cwd, scripts = (tmp_path / name for name in ("home", "cwd", "scripts"))
    for folder in (home, cwd, scripts):
        folder.mkdir()
    (cwd / "chemotion_api.py").write_text("raise SystemExit('planted module imported')\n", encoding="utf-8")
    (scripts / "driver.py").write_text(DRIVER, encoding="utf-8")
    env = dict(os.environ, HOME=str(home), XDG_CONFIG_HOME=str(home / "config"),
               XDG_STATE_HOME=str(home / "state"))
    env.pop("PYTHONPATH", None)
    process = subprocess.run([sys.executable, str(scripts / "driver.py"), str(ROOT), str(FAKE)],
                             cwd=cwd, env=env, capture_output=True, text=True, timeout=120)
    assert process.returncode == 0, process.stderr
    assert process.stdout.startswith("echo: go")


@pytest.fixture
def saved_settings(tmp_path, monkeypatch):
    """Desktop settings whose secrets are in the keyring (empty in the file)."""
    import config as app_config

    monkeypatch.setattr(app_config, "CONFIG_FILE", tmp_path / "config.json")
    monkeypatch.setattr(app_config, "CONFIG_DIR", tmp_path)
    monkeypatch.delenv("CHEMOTION_PASSWORD", raising=False)
    monkeypatch.delenv("KI_TOOLBOX_API_KEY", raising=False)
    app_config.write_private_json(app_config.CONFIG_FILE, {
        "url": "http://chemotion.test", "user": "u", "password": "", "ai_token": "",
        "ai_url": "http://ai.test", "ai_model": "m", "secret_store": "keyring"})


def test_saved_settings_without_keyring_module(saved_settings, monkeypatch):
    import keystore

    monkeypatch.setattr(keystore, "_store", False)
    monkeypatch.setattr(keystore, "_problem", "no system keyring: No module named 'gi'")
    monkeypatch.setattr(keystore, "PROBE_RETRY_S", float("inf"))
    with pytest.raises(ValueError) as error:
        headless.saved_config()
    message = str(error.value)
    assert "CHEMOTION_PASSWORD" in message and "KI_TOOLBOX_API_KEY" in message
    assert "--system-site-packages" in message and "chemassistent.Config" in message
    # The environment stands in for the keyring.
    monkeypatch.setenv("CHEMOTION_PASSWORD", "pw")
    monkeypatch.setenv("KI_TOOLBOX_API_KEY", "token")
    config = headless.saved_config()
    assert (config.password, config.ai_token) == ("pw", "token")


def test_saved_settings_locked_keyring(saved_settings, keyring, monkeypatch):
    keyring.fail = True
    monkeypatch.setenv("KI_TOOLBOX_API_KEY", "token")
    with pytest.raises(ValueError) as error:
        headless.saved_config()
    message = str(error.value)
    assert "the Chemotion API token or password (or set CHEMOTION_PASSWORD)" in message and "AI token" not in message
    assert "--system-site-packages" not in message  # not a missing PyGObject


def test_saved_settings_with_keyring(saved_settings, keyring):
    keyring.secrets.update(password="secret", ai_token="tok")
    config = headless.saved_config()
    assert (config.password, config.ai_token) == ("secret", "tok")


def test_subagents(assistant, fake):
    """G14: approve gets the subagent of the code, subagent events reach on_subagent and
    Conversation.subagents, and new_conversation passes `subagents`."""
    sub = {"id": "call_d1", "index": 1, "task": "count the samples"}
    fake.script([{"subagents": [{**sub, "state": "done", "answer": "12 samples"}],
                  "calls": [{"purpose": "list", "code": "result = 1", "subagent": sub},
                            {"purpose": "main", "code": "result = 2"}]}])
    seen, events, executions = [], [], []

    def approve(purpose, code, subagent=None):
        seen.append((purpose, subagent))
        return True

    a = assistant(approve=approve, on_execution=executions.append)
    conv = a.conversations.new_conversation(on_subagent=events.append)
    conv.prompt("go")
    assert seen == [("list", sub), ("main", None)]
    assert [e["subagent"] for e in executions] == [sub, None]
    assert [e["state"] for e in events] == ["running", "done"]
    assert [(s["index"], s["answer"]) for s in conv.subagents] == [(1, "12 samples")]
    assert fake.received("new_conversation")[-1]["params"]["subagents"] is True
    a.conversations.new_conversation(subagents=False)
    assert fake.received("new_conversation")[-1]["params"]["subagents"] is False


def test_approve_without_subagent_parameter_still_works(assistant, fake):
    """An approve callback that does not name `subagent` (nor **kwargs) is called as before."""
    fake.script([{"calls": [{"purpose": "list", "code": "result = 1",
                             "subagent": {"id": "x", "index": 1, "task": "t"}}]}])
    seen = []
    conv = assistant(approve=lambda purpose, code, target="": seen.append(target) or True).conversations.new_conversation()
    conv.prompt("go")
    assert seen == ["chemotion"]


def test_chemotion_tool_options_and_mode(assistant, fake):
    """G18: chemotion_tools / chemotion_extended_tools are protocol params (left out for None),
    Conversation.chemotion_tools is what the program answers."""
    a = assistant()
    conv = a.conversations.new_conversation()
    params = fake.received("new_conversation")[-1]["params"]
    assert "chemotion_tools" not in params and "chemotion_extended_tools" not in params
    assert conv.chemotion_tools == "mcp"
    conv = a.conversations.new_conversation(chemotion_tools="skill", chemotion_extended_tools=True)
    params = fake.received("new_conversation")[-1]["params"]
    assert (params["chemotion_tools"], params["chemotion_extended_tools"]) == ("skill", True)
    assert conv.chemotion_tools == "skill"
    a.conversations.new_conversation(chemotion_extended_tools=False)
    assert fake.received("new_conversation")[-1]["params"]["chemotion_extended_tools"] is False


def test_chemotion_tool_call_reaches_approve_and_on_execution(assistant, fake):
    call = {"purpose": "make", "code": "x = 1", "tool": "create_collection",
            "arguments": {"label": "A"}, "effect": "write"}
    fake.script([{"calls": [call, {"purpose": "plain", "code": "y = 2"}]}])
    seen, executions = [], []

    def approve(purpose, code, tool=None, arguments=None, effect=None):
        seen.append((tool, arguments, effect))
        return True

    conv = assistant(approve=approve, on_execution=executions.append).conversations.new_conversation()
    conv.prompt("go")
    assert seen == [("create_collection", {"label": "A"}, "write"), (None, None, None)]
    assert [(e["tool"], e["arguments"], e["effect"]) for e in executions] == seen
    # a callback without these names (nor **kwargs) still works
    seen2 = []
    fake.script([{"calls": [call]}])
    assistant(approve=lambda purpose, code: seen2.append(purpose) or True).conversations.new_conversation().prompt("go")
    assert seen2 == ["make"]


def test_operation_call_reaches_approve_with_operation_via(assistant, fake):
    call = {"purpose": "x", "code": "x = 1", "tool": "get_sample", "arguments": {"operation": "get_sample"},
            "effect": "read", "operation_via": "run_read_operation"}
    fake.script([{"calls": [call, {"purpose": "plain", "code": "y = 2"}]}])
    seen, executions = [], []

    def approve(purpose, code, tool=None, operation_via=None):
        seen.append((tool, operation_via))
        return True

    conv = assistant(approve=approve, on_execution=executions.append).conversations.new_conversation()
    conv.prompt("go")
    assert seen == [("get_sample", "run_read_operation"), (None, None)]
    assert [(e["tool"], e["operation_via"]) for e in executions] == seen
