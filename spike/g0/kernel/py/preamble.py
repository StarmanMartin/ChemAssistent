# Runs INSIDE the Jupyter kernel. Defines the Chemotion runner; carries NO credentials
# (they come later through _ca_login, with a silent, history-less execute_request).
import base64 as _ca_b64, contextlib as _ca_contextlib, io as _ca_io, json as _ca_json, sys as _ca_sys
import traceback as _ca_traceback
from collections.abc import Mapping as _CaMapping
from enum import Enum as _CaEnum

_CA_MAX_ITEMS = 500
_CA_MAX_DEPTH = 6
_ca_instance = None
_ca_namespace = None
_ca_info = {}


def _ca_install_magic_shim():
    """python-magic needs libmagic; without it `import magic` fails. Same idea as windows/magic.py."""
    import mimetypes, os, types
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
    _ca_sys.modules["magic"] = module


def _ca_setup(release_dir):
    """Put the release folder first on sys.path and import chemotion_api from it."""
    import importlib, importlib.metadata, os
    global _ca_info
    release_dir = os.path.expanduser(release_dir)
    loaded = _ca_sys.modules.get("chemotion_api")
    if loaded is not None and not str(getattr(loaded, "__file__", "")).startswith(release_dir):
        return {"ok": False, "error": "chemotion_api of another release is already imported in this kernel"}
    if release_dir not in _ca_sys.path:
        _ca_sys.path.insert(0, release_dir)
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
    _ca_info = {"ok": True, "module_file": str(module.__file__), "module_version": getattr(module, "__version__", None),
                "dist_version": dists[0].version if dists else None, "libmagic": libmagic,
                "python": _ca_sys.version.split()[0]}
    return _ca_info


def _ca_login(payload_b64):
    """Log in once; the credentials arrive base64-encoded JSON, are never echoed and every error message
    is built here (no traceback with the call's source line leaves the kernel)."""
    global _ca_instance, _ca_namespace
    try:
        payload = _ca_json.loads(_ca_b64.b64decode(payload_b64))
        from chemotion_api import Instance
        instance = Instance(payload["url"], verify_ssl=bool(payload.get("verify_tls", True)))
        instance.test_connection()
        if payload.get("token"):
            instance.login_token(payload["token"])
            how = "token"
        else:
            instance.login(payload["user"], payload["password"])
            how = "user/password"
    except PermissionError:
        return {"ok": False, "error": "Login to Chemotion failed: check user and password in the settings."}
    except Exception as exc:
        return {"ok": False, "error": f"Cannot connect to Chemotion: {type(exc).__name__}"}
    _ca_instance = instance
    _ca_namespace = {"__name__": "__chemotion__", "instance": instance}
    return {"ok": True, "how": how}


def _ca_describe_object(obj):
    fields = {}
    for name in ("short_label", "name", "label", "element_type", "id", "email", "first_name", "last_name"):
        try:
            value = getattr(obj, name)
        except Exception:
            continue
        if value is None or callable(value):
            continue
        if isinstance(value, (str, int, float, bool)):
            fields[name] = value
    if not fields:
        return None
    if "element_type" in fields:
        try:
            fields["url"] = obj.url()
        except Exception:
            pass
        return fields
    return {"type": type(obj).__name__, **fields}


def _ca_to_jsonable(value, depth=0):
    if value is None or isinstance(value, (bool, int, float, str)):
        return value
    if isinstance(value, _CaEnum):
        return _ca_to_jsonable(value.value, depth)
    if depth >= _CA_MAX_DEPTH:
        return str(value)
    if isinstance(value, _CaMapping):
        return {str(k): _ca_to_jsonable(v, depth + 1) for k, v in list(value.items())[:_CA_MAX_ITEMS]}
    if isinstance(value, (list, tuple, set, frozenset)):
        items = []
        for index, item in enumerate(value):
            if index >= _CA_MAX_ITEMS:
                items.append(f"... (more than {_CA_MAX_ITEMS} items)")
                break
            items.append(_ca_to_jsonable(item, depth + 1))
        return items
    if hasattr(value, "isoformat"):
        return value.isoformat()
    described = _ca_describe_object(value)
    return described if described is not None else str(value)


def _ca_run(code_b64):
    """Run a snippet in the logged-in namespace; returns {ok, stdout, result, error}. A KeyboardInterrupt
    (the Go side's timeout) ends up in `error` like any other exception."""
    if _ca_instance is None:
        return {"ok": False, "stdout": "", "result": None, "error": "not logged in"}
    stdout = _ca_io.StringIO()
    try:
        code = _ca_b64.b64decode(code_b64).decode("utf-8")
        _ca_namespace.pop("result", None)
        compiled = compile(code, "<chemotion>", "exec")
        with _ca_contextlib.redirect_stdout(stdout), _ca_contextlib.redirect_stderr(stdout):
            exec(compiled, _ca_namespace)
    except BaseException:
        kind, exc, tb = _ca_sys.exc_info()
        text = "".join(_ca_traceback.format_exception(kind, exc, tb.tb_next if tb else None))
        return {"ok": False, "stdout": stdout.getvalue(), "result": None, "error": text}
    return {"ok": True, "stdout": stdout.getvalue(), "result": _ca_to_jsonable(_ca_namespace.get("result")),
            "error": ""}


def _ca_reply(value):
    """Wrap a JSON-able value so a user_expression returns it as application/json."""
    from IPython.display import JSON
    return JSON(_ca_json.loads(_ca_json.dumps(value, default=str)))


_ca_last = None


def _ca_call(function, argument):
    """Run a helper; keep its answer for the user_expression `_ca_reply(_ca_last)`."""
    global _ca_last
    _ca_last = function(argument) if argument is not None else function()
    return None
