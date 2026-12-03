# Runs INSIDE the Jupyter kernel. The block from MUTATING_CALLS to looks_read_only() was copied verbatim
# from agent.py's guard (tag python-final); it is the source now.
import ast

MUTATING_CALLS = {
    "save", "delete", "destroy", "restore", "undelete", "copy", "move", "move_to", "move_elements",
    "assign_to", "assign_elements", "remove", "remove_elements", "remove_from", "update",
    "upload", "login", "login_token", "commit", "revert", "abort",
    # files, processes and code execution
    "write", "writelines", "write_text", "write_bytes", "unlink", "truncate", "touch", "mkdir",
    "makedirs", "rmdir", "rmtree", "rename", "replace", "removedirs", "symlink", "link",
    "chmod", "chown", "system", "popen", "spawn", "execv", "execve", "kill", "terminate",
    "send_signal", "Popen", "run", "check_call", "check_output", "eval", "exec", "compile",
    "__import__",
}
MUTATING_PREFIXES = (
    "create_", "new_", "add_", "delete_", "remove_", "update_", "set_", "assign_", "upload_",
    "move_", "replace_", "write_", "save_", "insert_", "unassign_",
)
# Methods whose name looks mutating but that only build a local search query
# (chemotionapi's Search; see the "Search" section of the skill).
ALLOWED_CALLS = {"add_search_condition"}
# Modules a read-only snippet has no business importing.
BANNED_MODULES = {"os", "subprocess", "shutil", "ctypes", "importlib", "multiprocessing",
                  "pickle", "socket"}


def looks_read_only(code: str) -> tuple[bool, str]:
    """(True, "") if the snippet only reads data, else (False, why).

    Used by auto-run mode ("readonly"): code the check does not clear waits
    for the user's confirmation like in "off" mode.
    """
    try:
        tree = ast.parse(code)
    except SyntaxError as exc:
        return False, f"the code does not parse ({exc.msg}, line {exc.lineno})"
    except (ValueError, RecursionError):
        return False, "the code could not be parsed"

    modules: set[str] = set()
    for node in ast.walk(tree):
        if isinstance(node, ast.Import):
            modules.update(alias.name.split(".")[0] for alias in node.names)
        elif isinstance(node, ast.ImportFrom) and node.module:
            modules.add(node.module.split(".")[0])
    banned = sorted(modules & BANNED_MODULES)
    if banned:
        return False, f"it imports {', '.join(banned)}"

    for node in ast.walk(tree):
        if isinstance(node, ast.Delete):
            return False, "it deletes something"
        if not isinstance(node, ast.Call):
            continue
        func = node.func
        if isinstance(func, ast.Name):
            name = func.id
        elif isinstance(func, ast.Attribute):
            name = func.attr
        else:
            # getattr(...)() and friends: not recognizable, so not read-only.
            return False, "it calls something that is not a plain name or method"
        if name in ALLOWED_CALLS:
            continue
        if name == "open":
            mode_arg = None
            if len(node.args) > 1:
                mode_arg = node.args[1]
            else:
                mode_arg = next((kw.value for kw in node.keywords if kw.arg == "mode"), None)
            if mode_arg is None:
                continue  # open(path) defaults to reading
            if not isinstance(mode_arg, ast.Constant) or not isinstance(mode_arg.value, str):
                return False, "it opens a file with a computed mode"
            if set(mode_arg.value) & set("wax+"):
                return False, f'it opens a file for writing (mode "{mode_arg.value}")'
            continue
        if name in MUTATING_CALLS:
            return False, f"it calls {name}()"
        if any(name.startswith(prefix) for prefix in MUTATING_PREFIXES):
            return False, f"it calls {name}()"
    return True, ""


def _ca_readonly(code_b64):
    import base64
    code = base64.b64decode(code_b64).decode("utf-8", "replace")
    ok, reason = looks_read_only(code)
    return {"ok": bool(ok), "reason": reason}
