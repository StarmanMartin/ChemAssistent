"""The real wrapper against the real Go program (G8 integration): headless.py → chem-assistent-headless
→ the scripted AI (fake_ai) and a real JupyterLab whose kernel logs in to the Chemotion test instance.

Gated like the Go live tests: CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1, the JupyterLab at
CHEMASSISTENT_JUPYTER_URL (default http://127.0.0.1:8899/) with its token in
CHEMASSISTENT_JUPYTER_TOKEN_FILE (default dev/g0/jupyter-token); needs `go` to build the program.
Nothing is created in the ELN (the delete snippet is rejected); the program's config and state go to
temp folders and it never reaches a keyring (the config is passed in).
"""
from __future__ import annotations

import os
import shutil
import subprocess
from pathlib import Path

import pytest

from chemassistent import headless
from chemassistent.config import Config

REPO = Path(__file__).resolve().parent.parent

pytestmark = pytest.mark.chemotion


@pytest.fixture(scope="module")
def program(tmp_path_factory) -> Path:
    if os.environ.get("CHEMASSISTENT_JUPYTER") != "1" or os.environ.get("CHEMASSISTENT_ELN") != "1":
        pytest.skip("set CHEMASSISTENT_JUPYTER=1 and CHEMASSISTENT_ELN=1 (and a JupyterLab) for the live test")
    go = shutil.which("go") or ("/usr/local/go/bin/go" if Path("/usr/local/go/bin/go").is_file() else None)
    if go is None:
        pytest.skip("go is not installed")
    out = tmp_path_factory.mktemp("headless-bin") / "chem-assistent-headless"
    subprocess.run([go, "build", "-o", str(out), "./cmd/chem-assistent-headless"], cwd=REPO / "go", check=True,
                   env={**os.environ, "CGO_ENABLED": "0"})
    return out


@pytest.fixture
def live_config(chemotion, fake_ai, tmp_path, monkeypatch) -> Config:
    token_file = Path(os.environ.get("CHEMASSISTENT_JUPYTER_TOKEN_FILE") or REPO / "dev/g0/jupyter-token")
    if not token_file.is_file():
        pytest.skip(f"no JupyterLab token file {token_file}")
    # The program's own folders (workspace next to the binary, config/state) are throwaway ones, and it
    # cannot reach the session keyring.
    for name in ("XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME"):
        monkeypatch.setenv(name, str(tmp_path / name.lower()))
    monkeypatch.setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/nonexistent/bus")
    return Config(url=chemotion["url"], user=chemotion["user"], password=chemotion["password"],
                  ai_url=fake_ai.url, ai_token="test-token", ai_model="test-model",
                  jupyter_url=os.environ.get("CHEMASSISTENT_JUPYTER_URL", "http://127.0.0.1:8899/"),
                  jupyter_token=token_file.read_text(encoding="utf-8").strip())


def test_wrapper_program_jupyter_eln(program, live_config, fake_ai, tmp_path):
    read = "print('collections ok')\nresult = instance.get_root_collection()\n"
    fake_ai.script_next(
        {"tool_calls": [{"name": "execute_python", "arguments": {"purpose": "Read the root", "code": read}}]},
        {"tool_calls": [{"name": "execute_python",
                         "arguments": {"purpose": "Delete things", "code": "instance.delete_everything()"}}]},
        {"content": "The root collection is there; I did not delete anything."},
    )
    approvals, executions = [], []

    def approve(purpose, code, read_only=False, target=""):
        approvals.append({"purpose": purpose, "read_only": read_only, "target": target})
        return "delete_everything" not in code

    with headless.ChemAssistent(live_config, approve=approve, program=str(program), jupyter=True,
                                exchange_dir=tmp_path / "exchange", on_execution=executions.append) as assistant:
        assert assistant.release.startswith("v")  # chosen from the server's ELN version (T22)
        conversation = assistant.conversations.new_conversation(chemotion_tools="skill")  # plain execute_python (tool mode gates it, G20)
        answer = conversation.prompt("Look at my collections, then clean up.")
        assert answer == "The root collection is there; I did not delete anything."

        assert [a["purpose"] for a in approvals] == ["Read the root", "Delete things"]
        assert approvals[0]["target"] == "chemotion" and approvals[1]["read_only"] is False
        assert [(e["purpose"], e["ran"], e["ok"]) for e in executions] == [
            ("Read the root", True, True), ("Delete things", False, False)]
        assert "collections ok" in executions[0]["answer"]

        # What the evals read: OpenAI-format messages and usage entries.
        messages = conversation.messages
        calls = [c for m in messages if m.get("role") == "assistant" for c in m.get("tool_calls") or []]
        assert [c["function"]["name"] for c in calls] == ["execute_python", "execute_python"]
        assert all(m.get("tool_call_id") for m in messages if m.get("role") == "tool")
        assert conversation.usage and all("input_tokens" in u and "seconds" in u for u in conversation.usage)

        outcome = assistant.run_code("print(variables['x'])\nresult = {'x': variables['x']}", {"x": "é"}, 120)
        assert outcome["ok"] and outcome["result"] == {"x": "é"} and "é" in outcome["stdout"]
        failed = assistant.run_code("raise ValueError('nope')", {}, 60)
        assert not failed["ok"] and "nope" in failed["error"]
        conversation.close()
