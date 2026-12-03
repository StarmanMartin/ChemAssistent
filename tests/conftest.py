"""Fixtures for the tests of the Python wrapper (`chemassistent`) and the evals:
a scripted AI endpoint, an in-memory keyring and the Chemotion test instance
(skipped when it is off).

Nothing here touches the user's real config or ELN: the keyring is in memory,
and the Chemotion tests only run against the local test instance from
chemotionapi's test_config (docker, port 3579).
"""
from __future__ import annotations

import json
import os
import sys
from pathlib import Path

import pytest

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE.parent))  # config/keystore, imported as top-level
sys.path.insert(0, str(HERE))         # fake_ai

import config as app_config  # noqa: E402  ("config" is pytest's hook argument
from fake_ai import FakeAI  # noqa: E402


def _package_from_source_tree() -> None:
    """`chemassistent` (the pip package, pyproject.toml) is this source tree,
    never an installed copy, and its modules are the top-level ones the
    fixtures below patch (keyring, config cache); only headless.py exists in
    the package alone. test_headless.py checks the package's own imports in a
    subprocess."""
    import importlib.util

    root = HERE.parent
    spec = importlib.util.spec_from_file_location("chemassistent", root / "__init__.py",
                                                  submodule_search_locations=[str(root)])
    package = importlib.util.module_from_spec(spec)
    sys.modules["chemassistent"] = package
    for name in ("keystore", "config"):
        module = __import__(name)
        sys.modules[f"chemassistent.{name}"] = module
        setattr(package, name, module)
    spec.loader.exec_module(package)


_package_from_source_tree()


# The login of the local test instance; chemotionapi's tests/config.json.
# CHEMOTION_TEST_CONFIG overrides the path, so the tests also run where the
# checkout lives elsewhere (CI).
TEST_CONFIG_PATHS = [
    Path(os.environ["CHEMOTION_TEST_CONFIG"]) if os.environ.get("CHEMOTION_TEST_CONFIG") else None,
    Path.home() / "Deveolop" / "KIT" / "chemotionapi" / "tests" / "config.json",
    HERE.parent.parent / "chemotionapi" / "tests" / "config.json",
]
# Where the Chemotion tests put what they create (test instance only).
TEST_COLLECTION = "/AIExamples/ChemAssistent tests"


def pytest_configure(config) -> None:
    config.addinivalue_line(
        "markers",
        "chemotion: needs the local Chemotion test instance "
        "(auto-skipped when it is down; deselect with -m 'not chemotion')")
    config.addinivalue_line(
        "markers",
        "jupyter: needs a JupyterLab (auto-skipped without it; deselect with -m 'not jupyter')")


@pytest.fixture(scope="session")
def chemotion_login() -> dict:
    """URL, user and password of the test instance, or skip."""
    for path in TEST_CONFIG_PATHS:
        if path is None or not path.is_file():
            continue
        try:
            data = json.loads(path.read_text(encoding="utf-8"))
        except ValueError:
            continue
        url = str(data.get("ELN_URL") or "").strip().rstrip("/")
        # 0.0.0.0 is how the container is configured; reach it on localhost.
        url = url.replace("//0.0.0.0", "//localhost")
        if url and data.get("ELN_USER"):
            return {"url": url, "user": str(data["ELN_USER"]), "password": str(data["ELN_PASS"])}
    pytest.skip("no chemotionapi test_config found (set CHEMOTION_TEST_CONFIG)")


@pytest.fixture(scope="session")
def chemotion(chemotion_login) -> dict:
    """The login, once it is known to work; skips when the instance is down."""
    pytest.importorskip("chemotion_api", reason="chemotion_api is not installed")
    from chemotion_api import Instance

    try:
        Instance(chemotion_login["url"]).test_connection().login(chemotion_login["user"],
                                                                 chemotion_login["password"])
    except Exception as exc:  # down, not set up, other credentials
        pytest.skip(f"the Chemotion test instance is not usable: {type(exc).__name__}: {exc}")
    problem = version_mismatch(chemotion_login["url"])
    if problem:
        pytest.skip(problem)
    return chemotion_login


def version_mismatch(url: str) -> str:
    """Why the installed chemotion_api does not fit the instance's ELN, or "".

    A release line vXYZ is made for ELN X.Y.Z (v312 -> 3.1.2, v401 -> 4.0.1).
    The other client logs in fine and fails on later requests (e.g. v312
    against ELN 4.0.1: 400 "id is invalid"), so the version is checked here.
    "" also when either version is unknown.
    """
    import re
    import urllib.request
    from importlib import metadata

    try:
        package = metadata.version("chemotion_api")
        with urllib.request.urlopen(f"{url}/about", timeout=10) as response:
            page = response.read(500_000).decode("utf-8", errors="replace")
    except (OSError, ValueError, metadata.PackageNotFoundError):
        return ""
    line = re.match(r"(\d{3,})", package)
    server = re.search(r"Version:\s*v?(\d+)\.(\d+)\.(\d+)", page)
    if not line or not server or line.group(1) == "".join(server.groups()):
        return ""
    return (f"chemotion_api {package} is made for ELN {'.'.join(line.group(1))}, the test instance runs "
            f"{'.'.join(server.groups())}: install the matching chemotionapi release line "
            f"(v{''.join(server.groups())}.*, e.g. pip install the matching chemotion-api)")


class FakeKeyring:
    """keystore's backend interface, in memory."""

    def __init__(self) -> None:
        self.secrets: dict[str, str] = {}
        self.fail = False  # every call raises KeystoreError
        self.on_read = None  # called by read_all() first (e.g. waits like an unlock prompt)
        self.reads = 0
        self.writes = 0  # write() and delete() calls

    def _check(self) -> None:
        import keystore

        if self.fail:
            raise keystore.KeystoreError("the keyring is locked")

    def read(self, key: str) -> str:
        self._check()
        return self.secrets.get(key, "")

    def read_all(self, keys) -> dict[str, str]:
        self.reads += 1
        if self.on_read is not None:
            self.on_read()
        self._check()
        return {key: value for key, value in self.secrets.items() if key in keys}

    def write(self, key: str, value: str, label: str) -> None:
        self.writes += 1
        self._check()
        self.secrets[key] = value

    def delete(self, key: str) -> None:
        self.writes += 1
        self._check()
        self.secrets.pop(key, None)


class NoRealKeyring:
    """Stands in for keystore's real backends: whatever makes backend() probe
    again (a reset _store, an expired failure), a test never reaches the
    user's keyring."""

    def __init__(self) -> None:
        import keystore

        raise keystore.KeystoreError("tests never use the real keyring")


@pytest.fixture(autouse=True)
def keyring(monkeypatch) -> FakeKeyring:
    """Every test gets an empty in-memory keyring, never the user's."""
    import keystore

    store = FakeKeyring()
    monkeypatch.setattr(keystore, "SecretService", NoRealKeyring)
    monkeypatch.setattr(keystore, "CredentialManager", NoRealKeyring)
    monkeypatch.setattr(keystore, "_store", store)
    # Restored afterwards: a probe in one test must not carry over to the next.
    monkeypatch.setattr(keystore, "_problem", "")
    monkeypatch.setattr(keystore, "_failed_at", 0.0)
    monkeypatch.setattr(app_config, "_secrets_cache", None)
    monkeypatch.setattr(app_config, "_reader", None)
    return store


@pytest.fixture
def no_keyring(monkeypatch) -> None:
    """A system without a keyring."""
    import keystore

    monkeypatch.setattr(keystore, "_store", False)
    monkeypatch.setattr(keystore, "_problem", "no Secret Service")
    # Never probed again: with _failed_at 0.0 the failure would count as
    # expired at once.
    monkeypatch.setattr(keystore, "PROBE_RETRY_S", float("inf"))


@pytest.fixture
def fake_ai():
    """A scripted AI endpoint; add turns with `script_next()`."""
    server = FakeAI()
    yield server
    server.close()
