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
_ca_creds = None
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
    if loaded is not None and not str(getattr(loaded, "__file__", "")).startswith(release_dir):
        return {"ok": False, "error": "chemotion_api of another release is already imported in this kernel"}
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


def _ca_connect(payload):
    """Log in like chemotion_runner.run(): the API token first, user/password as the fallback. The answer
    is {ok, error}; every message is built here (the text of a failure never holds a credential)."""
    global _ca_instance, _ca_creds
    try:
        from chemotion_api import Instance
        instance = Instance(payload["url"], verify_ssl=bool(payload.get("verify_tls", True)))
        login(instance.test_connection(), payload.get("user") or "", payload.get("password") or "",
              payload.get("token") or "")
    except PermissionError:
        return {"ok": False, "error": LOGIN_FAILED}
    except Exception as exc:
        return {"ok": False, "error": f"Cannot connect to Chemotion at {payload.get('url')}: {exc}"}
    _ca_instance = instance
    _ca_creds = payload
    return {"ok": True}


def _ca_login(payload_b64):
    """Once per kernel (and again when the credentials change): the credentials arrive as base64 JSON."""
    return _ca_connect(json.loads(_ca_b64.b64decode(payload_b64)))


def _ca_alive():
    """The login of the kernel is checked before every snippet (a session or JWT may have expired since):
    when the ELN does not accept it any more, log in again with the stored credentials."""
    if _ca_instance is None:
        return {"ok": False, "error": "not logged in"}
    try:
        if _ca_instance._con.get(CURRENT_USER_PATH).status_code == 200:
            return {"ok": True}
    except Exception:
        pass
    return _ca_connect(_ca_creds)


def _ca_run(payload_b64):
    """One snippet in a FRESH namespace (`instance`, `exchange`), stdout and stderr captured: the answer is
    chemotion_runner.run()'s {ok, stdout, result, error}. A KeyboardInterrupt (the Go side's timeout) ends
    up in `error` like any other exception."""
    alive = _ca_alive()
    if not alive["ok"]:
        return {"ok": False, "stdout": "", "result": None, "error": alive["error"]}
    stdout = io.StringIO()
    namespace = {"__name__": "__chemotion__", "instance": _ca_instance}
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
    try:
        result = to_jsonable(namespace.get("result"))
    except BaseException:
        text = "".join(traceback.format_exception(*sys.exc_info()))
        return {"ok": False, "stdout": stdout.getvalue(), "result": None, "error": text}
    return {"ok": True, "stdout": stdout.getvalue(), "result": result, "error": ""}
