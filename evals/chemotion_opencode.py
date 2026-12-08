"""OpenCode JSON event adapter and read-only inspection of a remote MCP."""

import json
import os
import queue
import re
import secrets
import signal
import subprocess
import tempfile
import threading
import time
from contextlib import contextmanager, nullcontext
from pathlib import Path
from urllib.parse import urlsplit, urlunsplit
from urllib.request import Request, urlopen


class BackendUnavailable(RuntimeError):
    """OpenCode could not connect to its configured MCP."""


def mcp_entries(config):
    mcp = config.get("mcp", {})
    return mcp.get("servers", mcp)


def load_config(path, server):
    config = json.loads(path.read_text(encoding="utf-8"))
    entry = mcp_entries(config).get(server)
    if not entry or entry.get("type") != "remote" or entry.get("enabled") is False or entry.get("disabled"):
        raise ValueError(f"{path} needs an enabled remote MCP named {server!r}")
    return config, entry


def model_ids(config, provider, aliases):
    models = (config.get("providers") or config.get("provider") or {}).get(provider, {}).get("models", {})
    ids = {spec.get("modelID") or spec.get("id") or name: f"{provider}/{name}" for name, spec in models.items()}
    if missing := set(aliases) - ids.keys():
        raise ValueError(f"{provider} in OpenCode needs model mappings for {', '.join(sorted(missing))}")
    return {alias: ids[alias] for alias in aliases}


def resolve(value):
    def substitute(match):
        kind, name = match.groups()
        if kind == "file":
            return Path(name).expanduser().read_text(encoding="utf-8").strip()
        if name not in os.environ:
            raise ValueError(f"OpenCode MCP requires environment variable {name}")
        return os.environ[name]

    return re.sub(r"{(env|file):([^{}]+)}", substitute, value)


def native_eln(entry, api_token=None):
    """The native MCP route and REST API are served by the same ELN."""
    url = urlsplit(resolve(entry["url"]))
    suffix = "/api/v1/mcp"
    if not url.path.rstrip("/").endswith(suffix):
        return None
    token = (api_token or "").strip()
    if not token:
        header = next((value for key, value in entry.get("headers", {}).items()
                       if key.casefold() == "authorization"), "")
        scheme, _, token = resolve(header).partition(" ")
        if scheme.casefold() != "bearer" or not token.strip():
            raise ValueError("Set CHEMOTION_EVAL_API_TOKEN to a Chemotion REST API token for the MCP account")
    if url.scheme not in ("http", "https") or not url.hostname or url.username or url.password:
        raise ValueError("The native Chemotion MCP needs a valid HTTP(S) URL")
    origin = urlunsplit((url.scheme, url.netloc, url.path.rstrip("/")[:-len(suffix)], "", ""))
    return {"url": origin, "chemotion_token": token.strip(), "user": "", "password": "", "verify_tls": True}


def server_tools(entry, fixture=None):
    """Discover the actual capabilities without invoking a model or writing to the ELN."""
    url = resolve(entry["url"])
    headers = {key: resolve(value) for key, value in entry.get("headers", {}).items()}
    headers.update({"Content-Type": "application/json", "Accept": "application/json, text/event-stream"})
    call_id = 0

    def request(method, params=None, notification=False):
        nonlocal call_id
        message = {"jsonrpc": "2.0", "method": method}
        if params is not None:
            message["params"] = params
        if not notification:
            call_id += 1
            message["id"] = call_id
        with urlopen(Request(url, json.dumps(message).encode(), headers, method="POST"), timeout=15) as response:
            if response.headers.get("Mcp-Session-Id"):
                headers["Mcp-Session-Id"] = response.headers["Mcp-Session-Id"]
            if notification:
                return None
            if response.headers.get_content_type() == "text/event-stream":
                fragments = []
                for raw_line in response:
                    line = raw_line.decode("utf-8").rstrip("\r\n")
                    if line.startswith("data:"):
                        fragments.append(line[5:].lstrip())
                    elif not line and fragments:
                        data = json.loads("\n".join(fragments))
                        fragments.clear()
                        if data.get("id") == call_id:
                            break
                else:
                    raise RuntimeError(f"MCP returned no response for {method}")
            else:
                data = json.load(response)
        if "error" in data or "result" not in data:
            raise RuntimeError(f"MCP request {method} failed (code {data.get('error', {}).get('code')})")
        return data["result"]

    init = request("initialize", {"protocolVersion": "2025-03-26", "capabilities": {},
                                  "clientInfo": {"name": "chemotion-eval", "version": "1"}})
    headers["MCP-Protocol-Version"] = init["protocolVersion"]
    request("notifications/initialized", notification=True)
    schema = {}
    cursor = None
    seen = set()
    while True:
        page = request("tools/list", {"cursor": cursor} if cursor else {})
        schema.update({tool["name"]: tool.get("inputSchema", {}).get("properties", {}) for tool in page["tools"]})
        cursor = page.get("nextCursor")
        if not cursor:
            break
        if cursor in seen:
            raise RuntimeError("MCP repeated a tools/list cursor")
        seen.add(cursor)
    if fixture is not None:
        if "list_collections" not in schema:
            raise RuntimeError("MCP needs list_collections to verify the fixture target")
        arguments = {"max_depth": 1} if "max_depth" in schema["list_collections"] else {}
        result = request("tools/call", {"name": "list_collections", "arguments": arguments})
        if result.get("isError"):
            raise RuntimeError("MCP could not list collections with its configured credentials")
        nodes = [result.get("structuredContent")]
        for item in result.get("content", []):
            if item.get("type") == "text":
                try:
                    nodes.append(json.loads(item["text"]))
                except ValueError:
                    continue
        path, identifier = fixture
        if not any(fixture_visible(node, path, identifier) for node in nodes):
            raise RuntimeError("MCP cannot see the fresh fixture. Check that it uses the same ELN and account")
    return set(schema)


def fixture_visible(node, path, identifier):
    if isinstance(node, dict):
        actual_path = node.get("path") or node.get("label") or ""
        if str(actual_path).strip("/") == path.strip("/") and str(node.get("id")) == str(identifier):
            return True
        return any(fixture_visible(value, path, identifier) for value in node.values())
    if isinstance(node, list):
        return any(fixture_visible(value, path, identifier) for value in node)
    return False


def pending_action_ids(value):
    """Extract native Chemotion's pending write IDs from actual MCP results."""
    if isinstance(value, dict):
        identifier = value.get("action_id")
        if value.get("status") == "pending_approval" and isinstance(identifier, (int, str)):
            return {str(identifier)}
        return set().union(*(pending_action_ids(item) for item in value.values()))
    if isinstance(value, list):
        return set().union(*(pending_action_ids(item) for item in value))
    if isinstance(value, str) and value.lstrip().startswith(("{", "[")):
        try:
            return pending_action_ids(json.loads(value))
        except ValueError:
            pass
    return set()


def event_result(stdout):
    events = []
    usage = []
    text = {}
    tools = {}
    completed_tools = set()
    pending = set()
    error = ""
    for line in stdout.splitlines():
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict):
            continue
        events.append(event)
        part = event.get("part") or {}
        match event.get("type"):
            case "text":
                text.setdefault(part.get("messageID", ""), []).append(part.get("text", ""))
            case "tool_use":
                tool = part.get("tool", "unknown")
                tools[tool] = tools.get(tool, 0) + 1
                state = part.get("state") or {}
                if state.get("status") == "completed":
                    completed_tools.add(tool)
                pending |= pending_action_ids(state.get("output"))
                pending |= pending_action_ids((state.get("metadata") or {}).get("content"))
            case "step_finish":
                usage.append(token_usage(part))
            case "error":
                data = event.get("error") or {}
                error = str(data.get("message") or data.get("data", {}).get("message") or "OpenCode agent error")
    answer = "\n".join(text[next(reversed(text))]).strip() if text else ""
    return {"answer": answer, "requests": usage, "tool_calls": tools,
            "completed_tools": sorted(completed_tools), "pending_actions": sorted(pending),
            "transcript": events, "error": error}


def token_usage(part):
    counts = part.get("tokens") or {}
    cache = counts.get("cache") or {}
    input_tokens = counts.get("input")
    output_tokens = counts.get("output")
    reasoning = counts.get("reasoning")
    # OpenCode reports uncached input and visible output separately.
    if input_tokens is not None:
        input_tokens += (cache.get("read") or 0) + (cache.get("write") or 0)
    if output_tokens is not None:
        output_tokens += reasoning or 0
    return {"input_tokens": input_tokens, "output_tokens": output_tokens, "cached_tokens": cache.get("read"),
            "reasoning_tokens": reasoning, "cost": part.get("cost") or None}


def api_json(executable, connection, path, directory, env):
    try:
        response = subprocess.run([executable, "api", *connection, "GET", path],
                                  cwd=directory, env=env, text=True, capture_output=True, timeout=5, check=True)
        return json.loads(response.stdout)
    except (subprocess.SubprocessError, ValueError):
        return None


def session_usage(executable, connection, directory, env, events):
    # OpenCode can close the CLI stream before emitting the final step_finish.
    session = next((event["sessionID"] for event in events if event.get("sessionID")), None)
    if not session or not re.fullmatch(r"[a-zA-Z0-9_-]+", session):
        return []
    messages = api_json(executable, connection, f"/api/session/{session}/message?limit=200", directory, env)
    if isinstance(messages, dict):
        messages = messages.get("data")
    if not isinstance(messages, list):
        return []
    return [token_usage(message) for message in reversed(messages)
            if message.get("type") == "assistant" and message.get("tokens") is not None]


def tool_name(server, tool):
    return re.sub(r"[^a-zA-Z0-9_-]", "_", f"{server}_{tool}")


@contextmanager
def ready_server(executable, directory, env, server):
    """Wait for OpenCode's MCP connection before submitting a prompt."""
    env["OPENCODE_PASSWORD"] = secrets.token_urlsafe(24)
    with subprocess.Popen([executable, "serve", "--hostname", "127.0.0.1", "--port", "0"],
                          cwd=directory, env=env, text=True, stdout=subprocess.PIPE,
                          stderr=subprocess.DEVNULL) as process:
        announcement = queue.Queue()
        threading.Thread(target=lambda: announcement.put(process.stdout.readline()), daemon=True).start()
        try:
            try:
                line = announcement.get(timeout=15)
            except queue.Empty:
                raise BackendUnavailable("OpenCode server did not start within 15 seconds") from None
            match = re.search(r"server listening on (http://127\.0\.0\.1:\d+)", line)
            if not match:
                raise BackendUnavailable("OpenCode did not announce a loopback server URL")
            url = match[1]
            deadline = time.monotonic() + 15
            connection = ["--server", url]
            while time.monotonic() < deadline:
                catalog = api_json(executable, connection, "/api/mcp", directory, env)
                if connected_server(catalog, server):
                    yield connection
                    return
                time.sleep(0.25)
            raise BackendUnavailable(f"OpenCode did not connect to MCP {server!r} within 15 seconds")
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()


def connected_server(value, name):
    if isinstance(value, dict):
        state = value.get("status")
        if value.get("name", value.get("server", value.get("id"))) == name:
            return state == "connected" or state == {"status": "connected"}
        if name in value and isinstance(value[name], dict):
            return connected_server({"name": name, **value[name]}, name)
        return any(connected_server(item, name) for item in value.values())
    return isinstance(value, list) and any(connected_server(item, name) for item in value)


def run_opencode(executable, model, prompt, timeout, config, config_path, server, available):
    # The proved tool names form an allowlist. Disable other MCP entries in the selected config.
    entries = mcp_entries(config)
    allowed = {tool_name(server, tool) for tool in available}
    rules = {"*": "deny"} | {tool: "allow" for tool in sorted(allowed)}
    if "providers" in config:
        # OpenCode v2 defaults to a shared code-execution tool for MCP. Use individually scoped tools.
        mcp = {name: entry | {"disabled": True} for name, entry in entries.items() if name != server}
        mcp[server] = {key: value for key, value in entries[server].items()
                       if key in ("type", "url", "headers", "protocol")}
        mcp[server].update(codemode=False, oauth=False)
        permissions = [{"action": name, "resource": "*", "effect": access} for name, access in rules.items()]
        provider, model_key = model.split("/", 1)
        configured = config["providers"][provider]["models"][model_key]
        capabilities = {"tools": True, "input": ["text"], "output": ["text"]} | configured.get("capabilities", {})
        model_options = {"capabilities": capabilities, "body": {"stream_options": {"include_usage": True}}}
        overlay = {"mcp": {"servers": mcp}, "permissions": permissions, "share": "disabled", "update": "disable",
                   "providers": {provider: {"models": {model_key: model_options}}}}
    else:
        mcp = {name: {"enabled": False} for name in entries if name != server}
        mcp[server] = entries[server]
        overlay = {"mcp": mcp, "permission": rules, "share": "disabled", "autoupdate": False}
    env = os.environ | {"OPENCODE_CONFIG_CONTENT": json.dumps(overlay), "OPENCODE_DISABLE_PROJECT_CONFIG": "1",
                        "OPENCODE_CONFIG": str(config_path)}
    env.pop("CHEMOTION_EVAL_API_TOKEN", None)
    with tempfile.TemporaryDirectory(prefix="chemotion-opencode-") as directory:
        env["PWD"] = directory  # The v2 CLI resolves its working location from PWD.
        server_context = ready_server(executable, directory, env, server) if "providers" in config else (
            nullcontext(["--standalone"])
        )
        with server_context as connection:
            process = subprocess.Popen(
                [executable, "run", *connection, "--format", "json", "--model", model,
                 "--title", "Chemotion evaluation", "--auto", prompt],
                cwd=directory, env=env, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                start_new_session=(os.name == "posix"),
            )
            timed_out = False
            try:
                stdout, _ = process.communicate(timeout=timeout)
            except (KeyboardInterrupt, subprocess.TimeoutExpired) as exc:
                if process.poll() is None:
                    if os.name == "posix":
                        os.killpg(process.pid, signal.SIGKILL)
                    else:
                        process.kill()
                stdout, _ = process.communicate()
                if isinstance(exc, KeyboardInterrupt):
                    raise
                timed_out = True
            result = event_result(stdout)
            if connection[0] == "--server" and not timed_out:
                complete_usage = session_usage(executable, connection, directory, env, result["transcript"])
                if len(complete_usage) > len(result["requests"]):
                    result["requests"] = complete_usage
    result["timed_out"] = timed_out
    if timed_out:
        result["error"] = f"OpenCode timed out after {timeout} seconds"
    elif process.returncode:
        # Keep malformed CLI output and configuration diagnostics out of result transcripts.
        result["error"] = result["error"] or f"OpenCode exited with status {process.returncode}"
    elif not result["answer"] and not result["tool_calls"]:
        result["error"] = result["error"] or "OpenCode emitted no answer or tool events"
    elif not allowed.intersection(result["completed_tools"]):
        result["error"] = result["error"] or f"No {server} MCP tool completed successfully"
    return result
