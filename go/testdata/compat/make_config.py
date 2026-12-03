#!/usr/bin/env python
"""Compatibility fixtures for go/internal/config (dev tooling, run by hand).

  make_config.py generate     write go/testdata/compat/config/<case>/ with what
                              Python's config.py writes and reads
  make_config.py --check DIR  verify the cases a Go test wrote into DIR/config/
                              (CHEMASSISTENT_COMPAT_OUT=DIR go test ./internal/config)

Run it with the repo's venv:
  /home/martin/Deveolop/KIT/ChemAssistent/.venv/bin/python go/testdata/compat/make_config.py generate

It never touches the real config, state or keyring: XDG_CONFIG_HOME and
XDG_STATE_HOME point to a temp dir before config.py is imported, and keystore
is replaced by an in-memory keyring (or none).

A case directory holds config.json, optionally keyring.json (the secrets in
the keyring; no file = a system without keyring) and expected.json
({"raw": read_raw_config(), "load": the fields of load_config(), or "error"}).
"""
from __future__ import annotations

import dataclasses
import json
import os
import shutil
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PYTHON = HERE / "python"  # frozen copy of the Python modules these generators use
OUT = HERE / "config"

SCRATCH = Path(tempfile.mkdtemp(prefix="compat-config-"))
os.environ["XDG_CONFIG_HOME"] = str(SCRATCH / "config")
os.environ["XDG_STATE_HOME"] = str(SCRATCH / "state")
os.environ["XDG_RUNTIME_DIR"] = str(SCRATCH / "run")
for name in ("CHEMOTION_PASSWORD", "KI_TOOLBOX_API_KEY", "GEMINI_API_KEY"):
    os.environ.pop(name, None)
sys.path.insert(0, str(PYTHON))

import config  # noqa: E402
import keystore  # noqa: E402


class FakeKeyring:
    """keystore's backend interface, in memory (never the real keyring)."""

    def __init__(self, secrets=None):
        self.secrets = dict(secrets or {})

    def read(self, key):
        return self.secrets.get(key, "")

    def read_all(self, keys):
        return {k: v for k, v in self.secrets.items() if k in keys}

    def write(self, key, value, label):
        self.secrets[key] = value

    def delete(self, key):
        self.secrets.pop(key, None)


def use_keyring(secrets):
    """None: no keyring at all; else a fake with these secrets."""
    keystore.PROBE_RETRY_S = float("inf")
    keystore._problem = "no Secret Service"
    keystore._store = False if secrets is None else FakeKeyring(secrets)
    keystore._failed_at = 0.0
    config._secrets_cache = None
    config._reader = None
    return keystore._store


def point_at(directory: Path):
    directory.mkdir(parents=True, exist_ok=True)
    config.CONFIG_DIR = directory
    config.CONFIG_FILE = directory / "config.json"


def normalized(value):
    """JSON round trip: tuples -> lists, RawConfig -> dict."""
    return json.loads(json.dumps(value))


COMMON_FIELDS = [f.name for f in dataclasses.fields(config.Config)]


def load_view(path: Path):
    try:
        loaded = config.load_config()
    except ValueError as exc:
        return {"error": str(exc).replace(str(path), "<CONFIG_FILE>")}
    return {"load": {name: normalized(getattr(loaded, name)) for name in COMMON_FIELDS}}


def snapshot(path: Path):
    """What Python reads from the case now."""
    raw = config.read_raw_config()
    return {"raw": normalized(dict(raw)), **load_view(path)}


# --- the cases Python writes ---

SETTINGS = {"url": "http://chemotion.test", "user": "u", "password": "p",
            "ai_url": "http://ai.test/v1", "ai_model": "m", "ai_token": "t",
            "jupyter_url": "http://j.test", "jupyter_token": "", "jupyter_password": "jp",
            "github_token": "gh"}

MCP = [
    {"name": "files", "command": "npx", "args": ["-y", "@x/server", 3, True], "env": {"B": "2", "A": 1}},
    {"name": "web", "url": "https://h.test/mcp", "headers": {"Authorization": "Bearer ä"}, "enabled": False},
    {"name": "files", "command": "duplicate name"},
    {"name": "bad__name", "command": "x"},
    {"name": "nothing"},
    {"name": "both", "command": "x", "url": "http://h"},
    {"name": "off0", "command": "c", "enabled": 0},
    "not an object",
]

EXTRA = {
    "dock_layout": {"zones": {"left": ["explorer"], "center": ["details"], "right": ["results"], "bottom": ["conversation"]},
                    "current": {"left": "explorer"}, "hidden": [], "sizes": {"left": 0.25, "right": 0.3, "bottom": 1e-05}},
    "explorer_types": ["sample", " wrk ", "sample", "reaction"],
    "zzz_unknown": {"nested": [1, 2.5, None, True, {"k": "ü 😀"}], "empty_list": [], "empty_dict": {}},
    "aaa_unknown": "kept in place",
    "big": 12345678901234567890,
}


def generate():
    cases = {}

    def write_case(name, secrets, setup):
        """setup(): writes the config (inside the scratch config dir)."""
        point_at(SCRATCH / "work" / name)
        store = use_keyring(secrets)
        setup()
        case = OUT / name
        if case.exists():
            shutil.rmtree(case)
        case.mkdir(parents=True)
        shutil.copy(config.CONFIG_FILE, case / "config.json")
        if secrets is not None:
            (case / "keyring.json").write_text(json.dumps(store.secrets, indent=2, sort_keys=True) + "\n")
        use_keyring(None if secrets is None else dict(store.secrets))
        config.CONFIG_FILE  # same file
        expected = snapshot(config.CONFIG_FILE)
        (case / "expected.json").write_text(json.dumps(expected, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
        cases[name] = case

    write_case("keyring", {}, lambda: config.save_raw_config(dict(SETTINGS)))
    write_case("plain", None, lambda: config.save_raw_config(dict(SETTINGS)))
    write_case("keyring_off", {}, lambda: config.save_raw_config({**SETTINGS, "use_keyring": False}))
    write_case("legacy_model", None, lambda: config.write_private_json(
        config.CONFIG_FILE, {"url": "http://chemotion.test", "user": "u", "password": "p", "ai_model": "ki-toolbox/claude-opus-5"}))
    write_case("legacy_model_unknown", None, lambda: config.write_private_json(
        config.CONFIG_FILE, {"url": "http://chemotion.test", "user": "u", "password": "p", "ai_model": "ki-toolbox/brand-new"}))
    write_case("mcp_servers", {}, lambda: config.save_raw_config({**SETTINGS, "mcp_servers": MCP}))
    write_case("unknown_keys", {}, lambda: config.save_raw_config({**SETTINGS, **EXTRA}))
    write_case("agent_gemini", {}, lambda: config.save_raw_config(
        {**SETTINGS, "agent": "gemini", "gemini_model": "gemini-flash", "gemini_token": "g"}))
    write_case("agent_claude", {}, lambda: config.save_raw_config({**SETTINGS, "agent": "claude", "claude_model": "opus"}))
    write_case("clamps", {}, lambda: config.save_raw_config(
        {**SETTINGS, "execution_timeout": "5", "prompt_width": 100.9, "auto_run": "bogus", "jupyter_folder": "/Lab/",
         "verify_tls": 0, "training_data": True, "developer_mode": True, "history_access": True}))
    write_case("incomplete", {}, lambda: config.save_raw_config({"url": "http://chemotion.test", "user": "u"}))
    write_case("incomplete_jupyter", {}, lambda: config.save_raw_config({**SETTINGS, "jupyter_password": ""}))
    write_case("plain_text_secrets_with_marker", {"password": "from keyring", "ai_token": "t2"}, lambda: config.write_private_json(
        config.CONFIG_FILE, {**SETTINGS, "password": "", "ai_token": "typed in the file", "secret_store": "keyring"}))
    write_case("save_setting", {}, lambda: (config.save_raw_config(dict(SETTINGS)),
                                           config.save_setting("explorer_types", ["reaction", "wrk"]),
                                           config.save_setting("dock_layout", {"sizes": {"left": 0.2}})))
    print(f"wrote {len(cases)} cases into {OUT}")


# --- checking what Go wrote ---

def check(directory: Path):
    root = directory / "config"
    cases = sorted(p for p in root.iterdir() if p.is_dir()) if root.is_dir() else []
    if not cases:
        sys.exit(f"no cases in {root}")
    failures = 0
    for case in cases:
        problems = check_case(case)
        print(("FAIL " if problems else "ok   ") + case.name)
        for problem in problems:
            print("     -", problem)
        failures += bool(problems)
    sys.exit(1 if failures else 0)


def check_case(case: Path):
    problems = []
    text = (case / "config.json").read_text(encoding="utf-8")
    raw_go = json.loads(text)
    # 1. the bytes are what json.dumps(indent=2) writes (same layout, ensure_ascii, trailing newline)
    if text != json.dumps(raw_go, indent=2) + "\n":
        problems.append("config.json differs from json.dumps(indent=2) + newline")
    mode = (case / "config.json").stat().st_mode & 0o777
    if mode != 0o600:
        problems.append(f"config.json mode is {mode:o}, not 600")
    # 2. Python reads the same values Go expects
    keyring = case / "keyring.json"
    secrets = json.loads(keyring.read_text()) if keyring.exists() else None
    work = SCRATCH / "check" / case.name
    point_at(work)
    shutil.copy(case / "config.json", work / "config.json")
    store = use_keyring(secrets)
    expected = json.loads((case / "expected.json").read_text(encoding="utf-8"))
    got = snapshot(config.CONFIG_FILE)
    for key, want in expected.get("raw", {}).items():
        # keys Python does not know (the Go-only chemotion_token) are not compared
        if key in ("chemotion_token", "restart_wait"):
            continue
        if got["raw"].get(key) != want:
            problems.append(f"raw[{key!r}]: Python reads {got['raw'].get(key)!r}, Go expected {want!r}")
    if "error" in expected:
        if got.get("error") != expected["error"]:
            problems.append(f"error: Python says {got.get('error')!r}, Go expected {expected['error']!r}")
    else:
        if "error" in got:
            problems.append(f"Python cannot load it: {got['error']}")
        else:
            for name, want in expected["load"].items():
                if got["load"].get(name) != want:
                    problems.append(f"load[{name!r}]: Python {got['load'].get(name)!r}, Go {want!r}")
    # 3. Python can save it again without losing what Go put there (unknown keys, Go-only secrets)
    before_keys = list(raw_go)
    use_keyring(secrets if secrets is None else dict(secrets))
    config.save_raw_config(config.read_raw_config())
    after = json.loads(config.CONFIG_FILE.read_text(encoding="utf-8"))
    for key in before_keys:
        if key not in after and key != "secret_store":
            problems.append(f"Python's save dropped {key!r}")
    if secrets is not None and keystore._store is not False:
        for key, value in secrets.items():
            if key == "chemotion_token" and keystore._store.secrets.get(key) != value:
                problems.append("Python's save changed the Go-only chemotion_token in the keyring")
    return problems


def main():
    args = sys.argv[1:]
    try:
        if args[:1] == ["generate"]:
            generate()
        elif args[:1] == ["--check"] and len(args) == 2:
            check(Path(args[1]))
        else:
            sys.exit(__doc__)
    finally:
        shutil.rmtree(SCRATCH, ignore_errors=True)


if __name__ == "__main__":
    main()
