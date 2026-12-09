"""A scripted stand-in for the Go program chem-assistent-headless, to test the
Python wrapper (tests/test_headless.py, tests/test_eval.py) without Go.

It speaks the protocol of dev/g8/design.md. Environment:
  FAKE_HEADLESS_LOG     every line it receives is appended there as JSON
                        ({"pid", "line"}), so tests see what the wrapper sent
  FAKE_HEADLESS_SCRIPT  a JSON list, one entry per `prompt` (the position is
                        kept in <script>.pos, shared by programs started one
                        after the other); an entry may hold
      answer         the final answer (default "echo: <text>")
      subagents      [{id, index, task, state, answer, error}]: `subagent` events
                     (state running, then the given end state) before the calls
      calls          [{purpose, code, target, read_only, answer, subagent, tool, arguments,
                      effect}]: tool/arguments/effect (G18, a chemotion_ tool call; G19: operation_via =
                      the run_*_operation wrapper, `tool` then the operation) go into the
                     `approve` and `execution` events; each asks
                     the wrapper to approve (event `approve`), then sends an
                     `execution` event (ran = approved)
      tool_calls     [{name, arguments, answer}]: extra tool calls that only
                     show up in the messages (report_api_bug, ...)
      usage          a usage entry (or a list of them) for this prompt
      error          {kind, message}: answers the prompt with an error
      wait_cancel    blocks until `cancel`, then ends with kind `stopped`
      crash          writes `crash` to stderr and exits with code 3
  FAKE_HEADLESS_START_ERROR  JSON {kind, message}: `start` fails with it
  FAKE_HEADLESS_CHEMOTION_TOOLS  what new_conversation answers as `chemotion_tools` (default:
                        "skill" for chemotion_tools "skill", else "mcp"; "none" = null)
  FAKE_HEADLESS_WARNING      text returned as start's version_warning
"""
import json
import os
import queue
import sys
import threading
import time
import uuid

LOG = os.environ.get("FAKE_HEADLESS_LOG")
SCRIPT = os.environ.get("FAKE_HEADLESS_SCRIPT")
out_lock = threading.Lock()


def send(message):
    with out_lock:
        sys.stdout.write(json.dumps(message) + "\n")
        sys.stdout.flush()


def next_entry():
    if not SCRIPT:
        return {}
    script = json.load(open(SCRIPT))
    pos_file = SCRIPT + ".pos"
    pos = int(open(pos_file).read()) if os.path.exists(pos_file) else 0
    open(pos_file, "w").write(str(pos + 1))
    return script[pos] if pos < len(script) else {}


requests = queue.Queue()
approvals: dict[int, queue.Queue] = {}
cancels: dict[str, threading.Event] = {}


def reader():
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        if LOG:
            with open(LOG, "a") as log:
                log.write(json.dumps({"pid": os.getpid(), "line": json.loads(line)}) + "\n")
        message = json.loads(line)
        method = message.get("method")
        params = message.get("params") or {}
        if method == "approve":
            approvals[params["request"]].put(bool(params["ok"]))
        elif method == "cancel":
            cancels.setdefault(params["conversation"], threading.Event()).set()
            send({"id": message["id"], "result": {}})
        else:
            requests.put(message)
    requests.put(None)


conversations: dict[str, dict] = {}
approval_ids = iter(range(1, 10**6))


def handle_prompt(message):
    params = message["params"]
    conversation = conversations[params["conversation"]]
    entry = next_entry()
    reply = {"id": message["id"]}
    if entry.get("crash"):
        sys.stderr.write("crash: the fake program was told to crash\n")
        sys.stderr.flush()
        os._exit(3)
    text = params["text"]
    cancels.setdefault(params["conversation"], threading.Event()).clear()
    conversation["messages"].append({"role": "user", "content": text})
    if entry.get("wait_cancel"):
        event = cancels.setdefault(params["conversation"], threading.Event())
        event.wait(30)
        event.clear()
        send({**reply, "error": {"kind": "stopped", "message": "The conversation was stopped."}})
        return
    for sub in entry.get("subagents") or []:
        base = {"event": "subagent", "conversation": params["conversation"], "id": sub["id"],
                "index": sub.get("index", 1), "task": sub.get("task", "")}
        send({**base, "state": "running", "answer": "", "error": ""})
        send({**base, "state": sub.get("state", "done"), "answer": sub.get("answer", ""), "error": sub.get("error", "")})
    for number, call in enumerate(entry.get("calls") or [], 1):
        request = next(approval_ids)
        approvals[request] = queue.Queue()
        started = time.monotonic()
        send({"event": "approve", "request": request, "conversation": params["conversation"],
              "purpose": call.get("purpose", ""), "code": call["code"], "target": call.get("target", "chemotion"),
              "read_only": bool(call.get("read_only")), "subagent": call.get("subagent"),
              "tool": call.get("tool"), "arguments": call.get("arguments"), "effect": call.get("effect"), "operation_via": call.get("operation_via")})
        ok = approvals[request].get(timeout=30)
        answer = (call.get("answer") or "Ran.") if ok else "Not run: code execution was not approved by the caller."
        send({"event": "execution", "conversation": params["conversation"], "target": call.get("target", "chemotion"),
              "purpose": call.get("purpose", ""), "code": call["code"],
              "seconds": round(time.monotonic() - started, 3), "ran": ok, "ok": ok, "answer": answer,
              "subagent": call.get("subagent"),
              "tool": call.get("tool"), "arguments": call.get("arguments"), "effect": call.get("effect"), "operation_via": call.get("operation_via")})
        conversation["messages"] += [
            {"role": "assistant", "content": None, "tool_calls": [{"id": f"c{number}", "type": "function", "function": {
                "name": "execute_python", "arguments": json.dumps({"purpose": call.get("purpose", ""), "code": call["code"]})}}]},
            {"role": "tool", "tool_call_id": f"c{number}", "content": answer}]
    for number, call in enumerate(entry.get("tool_calls") or [], 100):
        conversation["messages"] += [
            {"role": "assistant", "content": None, "tool_calls": [{"id": f"t{number}", "type": "function", "function": {
                "name": call["name"], "arguments": json.dumps(call.get("arguments") or {})}}]},
            {"role": "tool", "tool_call_id": f"t{number}", "content": call.get("answer", "")}]
    if entry.get("error"):
        send({**reply, "error": entry["error"]})
        return
    answer = entry.get("answer", f"echo: {text} (attachments: {len(params.get('attachments') or [])})")
    conversation["messages"].append({"role": "assistant", "content": answer})
    usage = entry.get("usage") or {"model": conversation["model"], "seconds": 0.01, "input_tokens": 10,
                                   "output_tokens": 5, "cached_tokens": None, "reasoning_tokens": None,
                                   "cost": None}
    conversation["usage"] += usage if isinstance(usage, list) else [usage]
    send({**reply, "result": {"answer": answer}})


def main():
    if "--version" in sys.argv:
        print("fake-headless 0.0")
        return
    threading.Thread(target=reader, daemon=True).start()
    config, started = {}, {}
    while True:
        message = requests.get()
        if message is None:
            return
        method, params = message.get("method"), message.get("params") or {}
        reply = {"id": message.get("id")}
        if method == "start":
            error = os.environ.get("FAKE_HEADLESS_START_ERROR")
            config = params.get("config") or {}
            started = params
            if error:
                send({**reply, "error": json.loads(error)})
            else:
                send({**reply, "result": {"version": "fake-0.0", "release": params.get("api_tag") or "v401.1.1",
                                          "version_warning": os.environ.get("FAKE_HEADLESS_WARNING", ""),
                                          "chemotion_tools": None}})
        elif method == "new_conversation":
            ident = uuid.uuid4().hex
            exchange = os.path.join(started["exchange_dir"], ident) if started.get("exchange_dir") else ""
            if exchange:
                os.makedirs(exchange, exist_ok=True)
            conversations[ident] = {"messages": [], "usage": [], "model": config.get("ai_model", ""),
                                    "subagents": params.get("subagents"),
                                    "extra_body": params.get("extra_body"), "origin": params.get("report_origin")}
            mode = os.environ.get("FAKE_HEADLESS_CHEMOTION_TOOLS") or (
                "skill" if (params.get("chemotion_tools") or config.get("chemotion_tools")) == "skill" else "mcp")
            send({**reply, "result": {"conversation": ident, "exchange": exchange, "notebook_url": "",
                                      "chemotion_tools": None if mode == "none" else mode}})
        elif method == "prompt":
            threading.Thread(target=handle_prompt, args=(message,), daemon=True).start()
        elif method == "state":
            conversation = conversations[params["conversation"]]
            send({**reply, "result": {"messages": conversation["messages"], "usage": conversation["usage"]}})
        elif method == "close":
            send({**reply, "result": {}})
        elif method == "run_code":
            send({**reply, "result": {"ok": True, "result": {"code": params["code"], "variables": params["variables"]},
                                      "stdout": "", "error": ""}})
        elif method == "shutdown":
            send({**reply, "result": {}})
            return
        else:
            send({**reply, "error": {"kind": "protocol", "message": f"unknown method {method}"}})


if __name__ == "__main__":
    main()
