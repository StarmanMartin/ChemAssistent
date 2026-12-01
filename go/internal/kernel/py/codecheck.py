# Runs INSIDE the Jupyter kernel: is this code well-formed Python (ast.parse, as training.py's _python())?
def _ca_codecheck(code_b64):
    import ast
    import base64
    code = base64.b64decode(code_b64).decode("utf-8", "replace")
    try:
        ast.parse(code)
    except SyntaxError as exc:
        return {"ok": False, "error": f"SyntaxError: {exc.msg} (line {exc.lineno})"}
    except (ValueError, RecursionError, MemoryError) as exc:
        return {"ok": False, "error": f"{type(exc).__name__}: {exc}"}
    return {"ok": True, "error": ""}
