# Runs INSIDE the Jupyter kernel (sent by the Go app, never on the desktop): chemotion_runner.py for a
# kernel. Carries NO credentials: they arrive later through _ca_login, in a silent, history-less request.
# The block between the two markers is a verbatim copy of chemotion_runner.py (MAX_ITEMS .. login());
# a Go test checks that it is still in sync.
from __future__ import annotations

import base64 as _ca_b64
import contextlib
import io
import json
import os
import sys
import traceback
from collections.abc import Mapping
from enum import Enum
from pathlib import Path

# --- begin: copy of chemotion_runner.py ---
MAX_ITEMS = 500
MAX_DEPTH = 6


def describe_object(obj) -> dict | None:
    """Collections, elements and users as small dicts instead of their repr."""
    fields = {}
    for name in ("short_label", "name", "label", "element_type", "id", "email", "first_name", "last_name"):
        try:
            value = getattr(obj, name)
        except Exception:  # lazy properties may hit the server and fail
            continue
        if value is None or callable(value):
            continue
        if isinstance(value, (str, int, float, bool)):
            fields[name] = value
    if not fields:
        return None
    if "element_type" in fields:
        # Elements open in the browser when the user clicks them in the panel.
        try:
            fields["url"] = obj.url()
        except Exception:  # not saved yet, or no url() in this version
            pass
        return fields
    return {"type": type(obj).__name__, **fields}


def to_jsonable(value, depth: int = 0):
    if value is None or isinstance(value, (bool, int, float, str)):
        return value
    if isinstance(value, Enum):
        return to_jsonable(value.value, depth)
    if depth >= MAX_DEPTH:
        return str(value)
    if isinstance(value, Mapping):
        return {str(key): to_jsonable(item, depth + 1) for key, item in list(value.items())[:MAX_ITEMS]}
    if isinstance(value, (list, tuple, set, frozenset)):
        items = []
        for index, item in enumerate(value):
            if index >= MAX_ITEMS:
                items.append(f"... (more than {MAX_ITEMS} items)")
                break
            items.append(to_jsonable(item, depth + 1))
        return items
    if hasattr(value, "isoformat"):
        return value.isoformat()
    described = describe_object(value)
    return described if described is not None else str(value)


# Answers 200 for a logged-in client on ELN 3.1 and 4.x; the token check.
CURRENT_USER_PATH = "/api/v1/users/current.json"


def login(instance, user: str, password: str, token: str = ""):
    """Log `instance` in: the API token first (login_token() checks nothing,
    so one request does), user/password when there is no token or the ELN
    refused it. Raises PermissionError when no way works. Shared with
    explorer.py (the Explorer's helper process)."""
    token = (token or "").strip()
    if token:
        instance.login_token(token)
        try:
            accepted = instance._con.get(CURRENT_USER_PATH).status_code == 200
        except Exception:
            # e.g. chemotion_api's TokenExpiredError for a JWT past its `exp`:
            # refused like a 401 when there is a password to fall back to.
            if not (user and password):
                raise
            accepted = False
        if accepted:
            return instance
        if not (user and password):
            raise PermissionError("the Chemotion API token was refused")
        # login() sends the session header: not with the refused token in it.
        instance._con.reset_bearer_token()
    return instance.login(user, password)
# --- end: copy of chemotion_runner.py ---

_ca_instance = None
# Only a hash of the credentials the login was made with (url, user, password, token, verify_tls): the
# credentials themselves never stay in the kernel (a snippet could read them).
_ca_key = None
_ca_info = {}
LOGIN_FAILED = "Login to Chemotion failed: check the API token or user and password in the settings."


def _ca_install_magic_shim():
    """python-magic needs libmagic; without it `import magic` fails. A stand-in that guesses the MIME type
    from the file name (the same idea as windows/magic.py)."""
    import mimetypes
    import os
    import types
    module = types.ModuleType("magic")

    class Magic:
        def __init__(self, mime=False, **_options):
            self.mime = mime

        def from_file(self, filename):
            guessed, _ = mimetypes.guess_type(os.fspath(filename))
            return guessed or ("application/octet-stream" if self.mime else "data")

        def from_buffer(self, _buffer):
            return "application/octet-stream" if self.mime else "data"

    module.Magic = Magic
    module.from_file = lambda f, mime=False: Magic(mime).from_file(f)
    module.from_buffer = lambda b, mime=False: Magic(mime).from_buffer(b)
    sys.modules["magic"] = module


def _ca_setup(release_dir):
    """Put the release folder first on sys.path and import chemotion_api from it."""
    import importlib
    import importlib.metadata
    import os
    global _ca_info
    release_dir = os.path.expanduser(release_dir)
    loaded = sys.modules.get("chemotion_api")
    # With the separator: v402.0.1 must not match a module from v402.0.10.
    if loaded is not None and not str(getattr(loaded, "__file__", "")).startswith(os.path.join(release_dir, "")):
        return {"ok": False, "other_release": True,
                "error": "chemotion_api of another release is already imported in this kernel"}
    if release_dir not in sys.path:
        sys.path.insert(0, release_dir)
    libmagic = True
    try:
        import magic  # noqa: F401
    except ImportError:
        libmagic = False
        _ca_install_magic_shim()
    try:
        module = importlib.import_module("chemotion_api")
    except Exception as exc:
        return {"ok": False, "error": f"import chemotion_api failed: {type(exc).__name__}: {exc}"}
    dists = list(importlib.metadata.distributions(name="chemotion-api", path=[release_dir]))
    _ca_info = {"ok": True, "module_file": str(module.__file__),
                "dist_version": dists[0].version if dists else None, "libmagic": libmagic,
                "python": sys.version.split()[0]}
    return _ca_info


def _ca_hash(payload):
    import hashlib
    fields = [payload.get("url") or "", payload.get("user") or "", payload.get("password") or "",
              payload.get("token") or "", "true" if payload.get("verify_tls", True) else "false"]
    return hashlib.sha256("\0".join(fields).encode("utf-8")).hexdigest()


def _ca_alive():
    """Does the ELN still accept the login (a session or JWT may have expired since)?"""
    if _ca_instance is None:
        return False
    try:
        return _ca_instance._con.get(CURRENT_USER_PATH).status_code == 200
    except Exception:
        return False


def _ca_scrub(secret):
    """Drop what IPython remembers of the cell that carried the credentials (the source lines of the cell
    in linecache, the last execution result with its raw cell), so no snippet can find them there."""
    import linecache
    for name, entry in list(linecache.cache.items()):
        lines = entry[2] if len(entry) > 2 and entry[2] else ()
        if any(secret in line for line in lines):
            linecache.cache.pop(name, None)
    try:
        shell = get_ipython()  # noqa: F821
        shell.last_execution_result = None
    except Exception:
        pass


def _ca_login(payload_b64):
    """Before every snippet: the credentials arrive as base64 JSON in a silent, history-less request. The
    kernel logs in only when their hash differs from that of the current login or the ELN no longer accepts
    the session; the payload is dropped at once (nothing keeps it: no global, no closure). The answer is
    {ok, error}; every message is built here (the text of a failure never holds a credential)."""
    global _ca_instance, _ca_key
    payload = {}
    try:
        payload = json.loads(_ca_b64.b64decode(payload_b64))
        key = _ca_hash(payload)
        if key == _ca_key and _ca_alive():
            return {"ok": True}
        _ca_instance = _ca_key = None
        from chemotion_api import Instance
        instance = Instance(payload["url"], verify_ssl=bool(payload.get("verify_tls", True)))
        login(instance.test_connection(), payload.get("user") or "", payload.get("password") or "",
              payload.get("token") or "")
        _ca_instance, _ca_key = instance, key
        return {"ok": True}
    except PermissionError:
        return {"ok": False, "error": LOGIN_FAILED}
    except Exception as exc:
        return {"ok": False, "error": f"Cannot connect to Chemotion at {payload.get('url')}: {exc}"}
    finally:
        payload = None
        _ca_scrub(payload_b64)


def _ca_scrub_result():
    try:
        get_ipython().last_execution_result = None  # noqa: F821
    except Exception:
        pass


def _ca_run(payload_b64):
    """One snippet in a FRESH namespace (`instance`, `exchange`), stdout and stderr captured: the answer is
    chemotion_runner.run()'s {ok, stdout, result, error}. A KeyboardInterrupt (the Go side's timeout) ends
    up in `error` like any other exception."""
    _ca_scrub_result()
    if _ca_instance is None:
        return {"ok": False, "stdout": "", "result": None, "error": "not logged in"}
    stdout = io.StringIO()
    namespace = {"__name__": "__chemotion__", "instance": _ca_instance}
    # chemotion_runner.py ran every snippet in a new process: an os.chdir() must not outlive the snippet.
    cwd = os.getcwd()
    try:
        request = json.loads(_ca_b64.b64decode(payload_b64))
        if request.get("exchange"):
            namespace["exchange"] = Path(os.path.expanduser(request["exchange"]))
            namespace["exchange"].mkdir(parents=True, exist_ok=True)
        compiled = compile(request["code"], "<chemotion>", "exec")
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stdout):
            exec(compiled, namespace)
    except BaseException:
        # Drop this function's frame so the traceback starts in the snippet.
        kind, exc, tb = sys.exc_info()
        text = "".join(traceback.format_exception(kind, exc, tb.tb_next if tb else None))
        return {"ok": False, "stdout": stdout.getvalue(), "result": None, "error": text}
    finally:
        try:
            os.chdir(cwd)
        except OSError:
            pass
    try:
        result = to_jsonable(namespace.get("result"))
    except BaseException:
        text = "".join(traceback.format_exception(*sys.exc_info()))
        return {"ok": False, "stdout": stdout.getvalue(), "result": None, "error": text}
    return {"ok": True, "stdout": stdout.getvalue(), "result": result, "error": ""}
