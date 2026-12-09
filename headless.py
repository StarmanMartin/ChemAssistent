"""Synchronous Python interface to the headless assistant.

The assistant itself is the Go program ``chem-assistent-headless``; this
module starts one per ``ChemAssistent`` and speaks its JSON-lines protocol
over stdin/stdout (design: dev/g8/design.md). Nothing of chemotion_api, the
agent or the snippet runner is imported here: code runs in the program's
JupyterLab kernel.
"""
from __future__ import annotations

import dataclasses
import inspect
import json
import os
import queue
import shutil
import signal
import subprocess
import tempfile
import threading
import traceback
import uuid
import warnings
import weakref
from collections.abc import Callable, Sequence
from pathlib import Path

from .config import AI_TOKEN_ENV, WINDOWS, Config, agent_of, ai_token, jupyter_problem, load_config, read_raw_config

# The program's file name, in $PATH and in the installed Go app.
PROGRAM_NAME = "chem-assistent-headless" + (".exe" if WINDOWS else "")
PROGRAM_ENV = "CHEMASSISTENT_HEADLESS"
# How much of the program's stderr a crash report keeps.
MAX_CRASH_CHARS = 3000
# How long the program gets to end after "shutdown" (it shuts the kernels down
# on the JupyterLab server first) / how long an interrupted prompt waits for
# the program's answer to the cancel.
SHUTDOWN_WAIT_S = 30
INTERRUPT_WAIT_S = 10
# Seconds on top of run_code's timeout_s for the answer to arrive.
RUN_CODE_SLACK_S = 60
# `start` may provision a chemotion_api release in the kernel.
START_TIMEOUT_S = 600


class AgentError(Exception):
    """The AI or the agent failed, or the prompt was stopped (cancel())."""


class HeadlessError(RuntimeError):
    """The headless program is missing, crashed or broke the protocol."""


class ChemotionVersionWarning(UserWarning):
    """The chemotion_api in the kernel is not made for the server's ELN version."""


def installed_program() -> Path:
    """Where the Go desktop app's installer puts the program."""
    if WINDOWS:
        base = Path(os.environ.get("LOCALAPPDATA") or Path.home() / "AppData" / "Local")
        return base / "ChemAssistentGo" / PROGRAM_NAME
    return Path.home() / ".local" / "share" / "chem-assistent-go" / PROGRAM_NAME


def find_program(program: str | os.PathLike | Sequence[str] | None = None) -> list[str]:
    """The command that starts the program: `program` (a path, or a command
    as a list), else $CHEMASSISTENT_HEADLESS, else `chem-assistent-headless`
    on the PATH, else the installed Go app's. HeadlessError names where it
    looked."""
    if program is not None:
        return [str(part) for part in program] if isinstance(program, (list, tuple)) else [str(program)]
    chosen = os.environ.get(PROGRAM_ENV)
    if chosen:
        if not Path(chosen).is_file():
            raise HeadlessError(f"{PROGRAM_ENV} points to {chosen}, which is not a file.")
        return [chosen]
    found = shutil.which("chem-assistent-headless")
    if found:
        return [found]
    installed = installed_program()
    if installed.is_file():
        return [str(installed)]
    raise HeadlessError(
        f"The headless program {PROGRAM_NAME} was not found: not in ${PROGRAM_ENV}, not on the PATH, not at "
        f"{installed}. Install the Go app (install-go.sh / install-go.ps1), build it with `go build -o "
        f"{PROGRAM_NAME} ./go/cmd/chem-assistent-headless`, or set {PROGRAM_ENV}.")


def _kill_tree(process: subprocess.Popen) -> None:
    """Kills the program and whatever it started."""
    if process.poll() is not None:
        return
    try:
        if WINDOWS:
            subprocess.run(["taskkill", "/F", "/T", "/PID", str(process.pid)], capture_output=True,
                           creationflags=subprocess.CREATE_NO_WINDOW)
        else:
            os.killpg(process.pid, signal.SIGKILL)  # start_new_session: its own group
    except OSError:
        pass
    process.kill()
    process.wait()


def saved_config() -> Config:
    """The desktop app's settings as a Config (read by this process). Without
    a readable keyring (a venv without PyGObject, a locked keyring)
    CHEMOTION_PASSWORD and KI_TOOLBOX_API_KEY may stand in for the secrets
    kept there. ChemAssistent("") does not use it: the program reads the
    saved settings itself."""
    raw = read_raw_config()
    if raw.keyring_problem:
        missing = []
        if not (os.environ.get("CHEMOTION_PASSWORD") or raw.get("password") or raw.get("chemotion_token")):
            missing.append("the Chemotion API token or password (or set CHEMOTION_PASSWORD)")
        if agent_of(raw) == "api" and not ai_token(raw):
            missing.append(f"the AI token (or set {AI_TOKEN_ENV})")
        if missing:
            hint = ""
            if "No module named 'gi'" in raw.keyring_problem:
                hint = (" Reading it needs PyGObject: on Linux create the virtual environment with "
                        "--system-site-packages (packages python3-gi and gir1.2-secret-1).")
            raise ValueError(
                f"The saved settings keep {' and '.join(missing)} in the system keyring, which cannot "
                f"be read here: {raw.keyring_problem}.{hint} Alternatively pass a chemassistent.Config.")
    return load_config(keyring_required=False)


def config_dict(config: Config, *, report_bugs: bool = False) -> dict:
    """`config` as the keys of config.json, which the program takes in `start`
    (secrets included; the program never saves it). Ollama goes as "ollama":
    as "api" with an empty token the program would fall back to
    KI_TOOLBOX_API_KEY and send it to the Ollama server."""
    if config.agent == "ollama":
        agent = {"agent": "ollama", "ollama_url": config.ai_url, "ollama_model": config.ai_model}
    else:
        agent = {"agent": "api", "ai_url": config.ai_url, "ai_token": config.ai_token, "ai_model": config.ai_model}
    return {"url": config.url, "user": config.user, "password": config.password,
            "chemotion_token": config.chemotion_token, "verify_tls": config.verify_tls, **agent,
            "execution_timeout": config.execution_timeout, "restart_wait": config.restart_wait,
            "jupyter_url": config.jupyter_url, "jupyter_token": config.jupyter_token,
            "jupyter_password": config.jupyter_password, "jupyter_folder": config.jupyter_folder,
            "jupyter_verify_tls": config.jupyter_verify_tls, "github_token": config.github_token,
            # Public issues only when the caller asks; a script must not read
            # the desktop's saved conversations.
            "developer_mode": report_bugs, "history_access": False}


def _raise(error: dict):
    """The exception for an error response of the program."""
    kind = str(error.get("kind") or "internal")
    message = str(error.get("message") or kind)
    if kind in ("config", "jupyter"):
        raise ValueError(message)
    if kind == "stopped":
        raise AgentError(message or "The conversation was stopped.")
    if kind == "agent":
        raise AgentError(message)
    raise HeadlessError(f"{kind}: {message}")


def _event_arguments(function: Callable, event: dict) -> dict:
    """The keyword arguments of an approval event that `function` takes by
    name (`target`, `read_only`, `subagent`, and for a
    chemotion_ tool call `tool`, `arguments`, `effect`, `operation_via`) or through
    **kwargs."""
    try:
        parameters = inspect.signature(function).parameters
    except (TypeError, ValueError):
        return {}
    extra = any(p.kind is inspect.Parameter.VAR_KEYWORD for p in parameters.values())
    values = {"target": str(event.get("target") or ""), "read_only": bool(event.get("read_only")),
              # the delegated task whose code this is ({id, index, task}), None for the main agent
              "subagent": event.get("subagent") or None,
              # G18: a chemotion_<tool> call: the tool's name (without prefix), its arguments (dict)
              # and its effect (read|write|destructive); None for plain execute_python
              "tool": event.get("tool") or None, "arguments": event.get("arguments"),
              "effect": event.get("effect") or None,
              # G19: for run_read_operation/run_write_operation `tool` is the delegated operation and
              # this is the wrapper's name (without prefix); None otherwise
              "operation_via": event.get("operation_via") or None}
    return {name: value for name, value in values.items() if extra or name in parameters}


class _Program:
    """One running headless program: the request/response bookkeeping and
    the events. Holds no reference to the ChemAssistent that owns it, so that
    one can be garbage collected (which ends the program)."""

    def __init__(self, command: list[str], approve, on_execution) -> None:
        self.approve = approve
        self.on_execution = on_execution
        self.conversation_callbacks: dict[str, Callable | None] = {}
        self.subagent_callbacks: dict[str, Callable | None] = {}
        self.subagents: dict[str, list[dict]] = {}  # conversation id -> its ended subagents
        self.warnings: list[str] = []
        self._ids = 0
        self._pending: dict[int, queue.Queue] = {}
        self._lock = threading.Lock()
        self._write_lock = threading.Lock()
        self._stderr: list[str] = []
        self.dead = ""
        self.closed = False
        try:
            self.process = subprocess.Popen(
                command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                encoding="utf-8", errors="replace", bufsize=1, start_new_session=not WINDOWS,
                creationflags=(subprocess.CREATE_NEW_PROCESS_GROUP | subprocess.CREATE_NO_WINDOW) if WINDOWS else 0)
        except OSError as exc:
            raise HeadlessError(f"Could not start {' '.join(command)}: {exc}") from exc
        self._readers = [threading.Thread(target=self._read_stdout, daemon=True),
                         threading.Thread(target=self._read_stderr, daemon=True)]
        for reader in self._readers:
            reader.start()

    # --- reading ---
    def _read_stderr(self) -> None:
        try:
            for line in self.process.stderr:
                self._stderr.append(line)
                del self._stderr[:-200]
        except (OSError, ValueError):
            pass

    def _read_stdout(self) -> None:
        try:
            for line in self.process.stdout:
                line = line.strip()
                if not line:
                    continue
                try:
                    message = json.loads(line)
                except ValueError:
                    self._stderr.append(line + "\n")  # not the protocol: keep it for a crash report
                    continue
                if not isinstance(message, dict):
                    continue
                if "event" in message:
                    self._event(message)
                elif isinstance(message.get("id"), int):
                    with self._lock:
                        waiting = self._pending.pop(message["id"], None)
                    if waiting is not None:
                        waiting.put(message)
        except (OSError, ValueError):
            pass
        finally:
            self._ended()

    def _ended(self) -> None:
        """stdout is closed: the program ended. Every waiting request fails."""
        try:
            self.process.wait(timeout=2)
        except subprocess.TimeoutExpired:
            pass
        self._readers[1].join(1)
        code = self.process.poll()
        tail = "".join(self._stderr).strip()[-MAX_CRASH_CHARS:]
        if self.closed:
            self.dead = "The headless program was shut down."
        else:
            self.dead = f"The headless program ended unexpectedly (exit code {code})." + (f"\n{tail}" if tail else "")
        with self._lock:
            waiting, self._pending = list(self._pending.values()), {}
        for item in waiting:
            item.put({"crash": self.dead})

    def _event(self, event: dict) -> None:
        kind = event.get("event")
        if kind == "approve":
            threading.Thread(target=self._approve, args=(event,), daemon=True).start()
        elif kind == "execution":
            for callback in (self.conversation_callbacks.get(str(event.get("conversation"))), self.on_execution):
                if callback is not None:
                    try:
                        callback(event)
                    except Exception:
                        traceback.print_exc()
        elif kind == "subagent":
            conversation = str(event.get("conversation"))
            if event.get("state") != "running":
                self.subagents.setdefault(conversation, []).append(event)
            callback = self.subagent_callbacks.get(conversation)
            if callback is not None:
                try:
                    callback(event)
                except Exception:
                    traceback.print_exc()
        elif kind == "warning":
            self.warnings.append(str(event.get("text") or ""))

    def _approve(self, event: dict) -> None:
        ok = False
        if self.approve is not None:
            try:
                ok = self.approve(str(event.get("purpose") or ""), str(event.get("code") or ""),
                                  **_event_arguments(self.approve, event)) is True
            except Exception:  # a failing approval function rejects the code
                traceback.print_exc()
        try:
            self._send({"method": "approve", "params": {"request": event.get("request"), "ok": ok}})
        except HeadlessError:
            pass

    # --- writing ---
    def _send(self, message: dict) -> None:
        if self.dead:
            raise HeadlessError(self.dead)
        try:
            with self._write_lock:
                self.process.stdin.write(json.dumps(message, ensure_ascii=False) + "\n")
                self.process.stdin.flush()
        except (OSError, ValueError) as exc:
            self._readers[0].join(3)  # the reader collects the crash report
            raise HeadlessError(self.dead or f"The headless program does not answer: {exc}") from exc

    def submit(self, method: str, params: dict | None = None) -> queue.Queue:
        """Sends a request; the answer arrives in the returned queue."""
        waiting: queue.Queue = queue.Queue()
        with self._lock:
            if self.dead:
                raise HeadlessError(self.dead)
            self._ids += 1
            request = self._ids
            self._pending[request] = waiting
        self._send({"id": request, "method": method, "params": params or {}})
        return waiting

    @staticmethod
    def wait(waiting: queue.Queue, timeout: float | None = None):
        """The result of a submitted request (raises its error). The short
        polling keeps Ctrl+C working everywhere."""
        waited = 0.0
        while True:
            try:
                message = waiting.get(timeout=0.5)
                break
            except queue.Empty:
                waited += 0.5
                if timeout is not None and waited >= timeout:
                    raise HeadlessError("The headless program did not answer in time.") from None
        if "crash" in message:
            raise HeadlessError(message["crash"])
        if message.get("error"):
            _raise(message["error"])
        return message.get("result")

    def request(self, method: str, params: dict | None = None, timeout: float | None = None):
        return self.wait(self.submit(method, params), timeout)

    # --- ending ---
    def shutdown(self) -> None:
        """Asks the program to end, kills its process tree if it does not."""
        if self.closed:
            return
        self.closed = True
        if self.process.poll() is None:
            try:
                self._send({"id": 0, "method": "shutdown", "params": {}})
                self.process.stdin.close()
            except (HeadlessError, OSError, ValueError):
                pass
            try:
                self.process.wait(timeout=SHUTDOWN_WAIT_S)
            except subprocess.TimeoutExpired:
                pass
        _kill_tree(self.process)  # also what the program started


def _start(command, approve, on_execution, params: dict) -> tuple[_Program, dict]:
    program = _Program(command, approve, on_execution)
    try:
        result = program.request("start", params, timeout=START_TIMEOUT_S)
    except BaseException:
        program.shutdown()
        raise
    return program, result if isinstance(result, dict) else {}


def version_warning(config: Config, api_path: str | os.PathLike | None = None, *,
                    program: str | os.PathLike | Sequence[str] | None = None) -> str:
    """The warning when the chemotion_api release the program would use does
    not fit the ELN version of `config.url`, else "". Starts a program for the
    check (`start` with `check_only`: no JupyterLab, AI settings or install
    needed). `api_path` is deprecated and ignored."""
    if api_path is not None:
        warnings.warn("api_path is ignored: the program picks the release from the server (api_tag=)",
                      DeprecationWarning, stacklevel=2)
    params = {"config": config_dict(config), "report_bugs": False, "jupyter": False, "exchange_dir": None,
              "api_tag": None, "workspace": None, "check_version": True, "check_only": True}
    process, result = _start(find_program(program), None, None, params)
    try:
        return str(result.get("version_warning") or "")
    finally:
        process.shutdown()


class ChemAssistent:
    """A headless assistant. An empty config uses the desktop settings (the
    program reads them). Starts one ``chem-assistent-headless`` process, which
    ends with close(), when the object is garbage collected or at exit.

    ``approve`` receives (purpose, code) and must return True to run code
    (it is called from a helper thread). It also gets ``target`` and
    ``read_only`` (the kernel's check whether the code only reads) as keyword
    arguments when it declares parameters of those names or **kwargs, and
    ``subagent`` ({id, index, task} of the delegated task whose code it is,
    None for the main agent).
    Generated code is rejected by default; approval is not a sandbox.
    ``on_execution``: called with the event dict ({conversation, target,
    purpose, code, seconds, ran, ok, answer}) after each execute_* call.
    ``report_bugs``: the agent reports chemotion_api bugs it finds with
    report_api_bug (a public GitHub issue with the config's github_token,
    else a draft).
    ``jupyter``: the agent also gets execute_jupyter in the config's
    JupyterLab; each conversation has its own notebook and kernel and an
    exchange folder below ``exchange_dir`` (default: a new temporary folder,
    kept), see ``Conversation.exchange``. There are no background jobs.
    ``check_version``: compare the server's ELN version with the
    chemotion_api release the program uses and warn with a
    ChemotionVersionWarning on a mismatch (also in ``version_warning``).
    ``api_tag``: use that chemotionapi release (e.g. "v401.1.1") instead of
    the one for the server's ELN version. ``api_path`` is deprecated and
    ignored.
    ``workspace``: the workspace (CHEMOTION_API.md, chemotionapi/ with its
    skills) the program uses instead of its own; None: its default.
    ``program``: the program (path or command list) instead of the lookup in
    find_program().
    """

    def __init__(self, config: Config | str = "", *,
                 approve: Callable[..., bool] | None = None, report_bugs: bool = False,
                 jupyter: bool = False, exchange_dir: str | os.PathLike | None = None,
                 check_version: bool = True, api_path: str | os.PathLike | None = None,
                 workspace: str | os.PathLike | None = None, api_tag: str | None = None,
                 on_execution: Callable[[dict], None] | None = None,
                 program: str | os.PathLike | Sequence[str] | None = None) -> None:
        if api_path is not None:
            warnings.warn("api_path is ignored: the program picks the chemotionapi release from the server "
                          "(use api_tag= to choose one)", DeprecationWarning, stacklevel=2)
        if config != "" and not isinstance(config, Config):
            raise TypeError('config must be a Config or "" to use saved settings')
        if isinstance(config, Config):
            if config.agent not in ("api", "ollama"):
                raise ValueError("The headless interface supports OpenAI-compatible API and Ollama agents only")
            if jupyter and not config.jupyter:
                raise ValueError(f"jupyter=True needs a JupyterLab in the config: "
                                 f"{jupyter_problem(dataclasses.asdict(config)) or 'jupyter_url is empty'}")
            self.config = dataclasses.replace(config, developer_mode=report_bugs, history_access=False)
            sent = config_dict(config, report_bugs=report_bugs)
        else:
            self.config = None  # the program's saved settings
            sent = None
        self.approve = approve
        self.jupyter = jupyter
        if jupyter:
            exchange_dir = Path(exchange_dir) if exchange_dir else Path(tempfile.mkdtemp(prefix="chemassistent-"))
        self.exchange_dir = Path(exchange_dir).expanduser().resolve() if jupyter else None
        self.workspace = Path(workspace).expanduser().resolve() if workspace is not None else None
        params = {"config": sent, "report_bugs": report_bugs, "jupyter": jupyter,
                  "exchange_dir": str(self.exchange_dir) if self.exchange_dir else None, "api_tag": api_tag,
                  "workspace": str(self.workspace) if self.workspace else None, "check_version": check_version}
        self._program, started = _start(find_program(program), approve, on_execution, params)
        self._finalizer = weakref.finalize(self, self._program.shutdown)
        self.version = str(started.get("version") or "")
        self.release = str(started.get("release") or "")
        # {"available", "minimum", "extended"} when the release has chemotion_api's MCP catalog, else None.
        self.chemotion_tools = started.get("chemotion_tools")
        self.version_warning = str(started.get("version_warning") or "") if check_version else ""
        for text in list(self._program.warnings):  # e.g. the release could not be chosen from the server
            warnings.warn(text, UserWarning, stacklevel=2)
        if self.version_warning:
            warnings.warn(self.version_warning, ChemotionVersionWarning, stacklevel=2)
        self.conversations = Conversations(self)

    def run_code(self, code: str, variables: dict | None = None, timeout_s: int = 300) -> dict:
        """Runs `code` in the kernel, logged in to Chemotion with `instance`
        predefined and `variables` as a dict named `variables`. Returns
        {ok, result, stdout, error}. Not approved by anyone: the caller's own
        code (the evals' setup, check and cleanup)."""
        result = self._program.request("run_code", {"code": code, "variables": variables or {},
                                                    "timeout_s": timeout_s}, timeout=timeout_s + RUN_CODE_SLACK_S)
        return result if isinstance(result, dict) else {"ok": False, "error": "the program sent no object"}

    def close(self) -> None:
        """Ends the program (and with it every conversation's kernel)."""
        self._finalizer()

    def __enter__(self) -> ChemAssistent:
        return self

    def __exit__(self, *exc_info) -> None:
        self.close()


class Conversations:
    def __init__(self, assistant: ChemAssistent) -> None:
        self._assistant = assistant

    def new_conversation(self, extra_body: dict | None = None, report_origin: str = "",
                         on_execution: Callable[[dict], None] | None = None, *, subagents: bool = True,
                         on_subagent: Callable[[dict], None] | None = None,
                         chemotion_tools: str | None = None,
                         chemotion_extended_tools: bool | None = None) -> Conversation:
        """`extra_body`: fields added to every chat completion request;
        `report_origin`: names the origin in bug reports; `on_execution`: as
        the assistant's, for this conversation only. `subagents`: the agent may
        delegate tasks to subagents (delegate_task, up to 3 at once);
        `on_subagent`: called with each subagent event ({conversation, id,
        index, task, state: running|done|failed|stopped, answer, error}).
        `chemotion_tools`: "auto" | "skill" | "mcp" (None: the saved setting;
        "mcp" is an error when the installed chemotion_api has no tool
        catalog); `chemotion_extended_tools`: also the admin, optional-service
        and version-history tools (None: the saved setting). The mode in use
        is `Conversation.chemotion_tools` ("mcp" or "skill"). `approve(purpose,
        code, ...)` and `on_execution` may also take `tool=`, `arguments=` and
        `effect=` (as well as `target=`, `read_only=`, `subagent=`): for a
        chemotion_<tool> call the tool name (without prefix), its arguments
        and "read"/"write"/"destructive"; None for plain execute_python.
        For `run_read_operation`/`run_write_operation` `tool` is the
        delegated operation and `operation_via=` the wrapper's name."""
        return Conversation(self._assistant, extra_body or {}, report_origin, on_execution,
                            subagents=subagents, on_subagent=on_subagent,
                            chemotion_tools=chemotion_tools, chemotion_extended_tools=chemotion_extended_tools)


class Conversation:
    """An independent conversation; prompt() returns the final answer."""

    def __init__(self, assistant: ChemAssistent, extra_body: dict, report_origin: str, on_execution, *,
                 subagents: bool = True, on_subagent: Callable[[dict], None] | None = None,
                 chemotion_tools: str | None = None, chemotion_extended_tools: bool | None = None) -> None:
        self._assistant = assistant  # keeps the program alive while a conversation is used
        self._program = assistant._program
        self._lock = threading.Lock()
        params = {"extra_body": extra_body, "report_origin": report_origin, "subagents": bool(subagents)}
        # None = the saved setting: the parameter is left out
        if chemotion_tools is not None:
            params["chemotion_tools"] = str(chemotion_tools)
        if chemotion_extended_tools is not None:
            params["chemotion_extended_tools"] = bool(chemotion_extended_tools)
        result = self._program.request("new_conversation", params)
        self.id: str = str(result.get("conversation") or uuid.uuid4().hex)
        self.exchange: Path | None = Path(result["exchange"]) if result.get("exchange") else None
        # "mcp" (chemotion_<tool> tools) or "skill" (execute_python with the skill); "" from an older program
        self.chemotion_tools: str = str(result.get("chemotion_tools") or "")
        self._notebook_url = str(result.get("notebook_url") or "")
        self._closed = False
        if on_execution is not None:
            self._program.conversation_callbacks[self.id] = on_execution
        if on_subagent is not None:
            self._program.subagent_callbacks[self.id] = on_subagent

    @property
    def notebook_url(self) -> str:
        """The conversation's notebook in JupyterLab ("" without)."""
        return self._notebook_url

    def _state(self) -> dict:
        result = self._program.request("state", {"conversation": self.id})
        return result if isinstance(result, dict) else {}

    @property
    def messages(self) -> list[dict]:
        """The conversation's messages (OpenAI format, without the system
        prompt, images as text notes)."""
        return list(self._state().get("messages") or [])

    @property
    def usage(self) -> list[dict]:
        """One entry per chat completion: model, seconds, input/output/cached/
        reasoning tokens, cost (None where the server did not say); a
        subagent's entries carry "subagent": its index."""
        return list(self._state().get("usage") or [])

    @property
    def subagents(self) -> list[dict]:
        """The subagents that ended in this conversation (their `subagent`
        events: id, index, task, state, answer, error), oldest first."""
        return list(self._program.subagents.get(self.id, []))

    def cancel(self) -> None:
        """Stops the running prompt(): it raises AgentError."""
        self._program.request("cancel", {"conversation": self.id}, timeout=30)

    def close(self) -> None:
        """Shuts the conversation's JupyterLab kernel down (the notebook and
        the exchange folder stay)."""
        if self._closed:
            return
        self._closed = True
        self._program.conversation_callbacks.pop(self.id, None)
        self._program.subagent_callbacks.pop(self.id, None)
        try:
            self._program.request("close", {"conversation": self.id}, timeout=60)
        except HeadlessError:
            if not self._program.dead:  # a dead program has no kernel of ours to shut down
                raise

    def prompt(self, text: str, attachments: list | tuple = ()) -> str:
        """Send `text` and return the final answer. `attachments`: files or
        folders (paths) the agent may read with this and later prompts
        (read_file/grep/list_files, a PDF's text, view_page)."""
        if not isinstance(text, str):
            raise TypeError("prompt text must be a string")
        if isinstance(attachments, (str, os.PathLike)):
            attachments = [attachments]
        paths = []
        for item in attachments:
            if not isinstance(item, (str, os.PathLike)):
                raise TypeError("attachments must be paths")
            path = Path(item).expanduser().resolve()
            if not path.exists():
                raise FileNotFoundError(f"attachment not found: {item}")
            paths.append(str(path))
        if not self._lock.acquire(blocking=False):
            raise RuntimeError("This conversation is already processing a prompt")
        try:
            waiting = self._program.submit("prompt", {"conversation": self.id, "text": text, "attachments": paths})
            try:
                result = self._program.wait(waiting)
            except KeyboardInterrupt:
                # Ctrl+C: stop the turn so every open tool call is answered,
                # and wait for it before the conversation is used again.
                try:
                    self._program.submit("cancel", {"conversation": self.id})
                    self._program.wait(waiting, INTERRUPT_WAIT_S)
                except (HeadlessError, AgentError, ValueError):
                    pass
                raise
            return str(result.get("answer") or "") if isinstance(result, dict) else ""
        finally:
            self._lock.release()
