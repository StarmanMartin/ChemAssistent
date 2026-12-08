# Runs INSIDE the Jupyter kernel: chemotion_api's MCP tool catalog (chemotion_api.mcp.catalog, release 402.1.0
# and later). It lists the tools and renders a tool call into Python source text. Nothing is executed here:
# arguments are only json.loads()ed and the source is returned as text.
def _ca_mcp_catalog():
    import importlib
    try:
        return importlib.import_module("chemotion_api.mcp.catalog"), None
    except ImportError as exc:
        # only a missing catalog is "no catalog"; a broken dependency (jsonschema) is a real error
        name = getattr(exc, "name", "") or ""
        if name in ("chemotion_api.mcp", "chemotion_api.mcp.catalog"):
            return None, {"ok": False, "no_catalog": True, "error": "this chemotion_api release has no MCP catalog"}
        return None, {"ok": False, "error": f"import of the MCP catalog failed: {type(exc).__name__}: {exc}"}


def _ca_mcp_guard(function):
    # An exception inside the catalog (a template bug, NameError included) is an answer, not a lost
    # helper: the Go side would take a NameError for a restarted kernel and set it up again.
    def guarded(*args):
        try:
            return function(*args)
        except Exception as exc:
            return {"ok": False, "error": f"chemotion_api's MCP catalog failed: {type(exc).__name__}: {exc}"}
    return guarded


@_ca_mcp_guard
def _ca_mcp_tools():
    catalog, problem = _ca_mcp_catalog()
    if problem:
        return problem
    tools = []
    for name, tool in sorted(catalog.registry().items()):
        tools.append({"name": name, "description": tool.description, "input_schema": tool.input_schema,
                      "effect": str(tool.effect), "extended": bool(tool.extended)})
    return {"ok": True, "tools": tools}


@_ca_mcp_guard
def _ca_mcp_render(args_b64, extended):
    import base64
    import json
    catalog, problem = _ca_mcp_catalog()
    if problem:
        return problem
    request = json.loads(base64.b64decode(args_b64).decode("utf-8"))
    catalog.set_extended(bool(extended))
    try:
        source = catalog.call(request["name"], request.get("arguments"))
    except catalog.ToolError as exc:
        return {"ok": False, "tool_error": True, "error": str(exc)}
    return {"ok": True, "source": source}
