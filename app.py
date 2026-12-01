"""ChemAssistent: a Chemotion icon in the top bar (the tray on Windows) that
opens a chat with an AI agent (agent.py) about the Chemotion ELN. Code the
agent wants to run is shown in the Results panel and runs only after the user
confirmed it — unless an auto-run mode is on (config key `auto_run`, and the
menu in the conversation header): then read-only or all code starts by
itself, and the card shows what ran. The header also switches the model of
the conversation, e.g. when the configured one fails; an error note offers
Retry, which repeats the request without a new message. The settings choose
the agent: the built-in one (agent.py, an OpenAI-compatible API or Ollama) or
a CLI agent (cli_agent.py: Claude Code, Codex), whose execute_python calls
arrive from mcp_bridge.py over ipc.py and become the same cards. With
JupyterLab configured, the built-in agent's execute_jupyter code runs there on
the same cards (jupyter.py), and both sides share the conversation's exchange
folder. Long calculations run there as background jobs (jobs.py): their
reports come back into the conversation as a new turn, a notification and a
menu entry tell the user about it when the conversation is not open."""
from __future__ import annotations

import base64
import importlib
import json
import logging
import os
import re
import secrets
import signal
import socket
import subprocess
import sys
import threading
import time
import webbrowser
from pathlib import Path

import gi

gi.require_version("Gtk", "3.0")
gi.require_version("Gdk", "3.0")

# Mutter ignores client window positioning on Wayland; the prompt must be
# centered and then grow to the work area, so run through XWayland (as
# vikunja-popups does). Must be set before Gtk is imported.
# Not under WSLg: once an X11 client sets a blank cursor, which GTK does while
# the user types, its Weston shows no mouse pointer over any X11 window until
# WSL restarts. GTK's Wayland backend hides it properly; Weston places the
# window itself (_grow() then just maximizes).
WSLG = bool(os.environ.get("WSL_DISTRO_NAME") and os.environ.get("WAYLAND_DISPLAY"))
if sys.platform.startswith("linux") and os.environ.get("DISPLAY") and not WSLG:
    os.environ["GDK_BACKEND"] = "x11"

from gi.repository import Gdk, Gio, GLib, Gtk, Pango  # type: ignore  # noqa: E402

try:
    gi.require_version("GdkX11", "3.0")
    from gi.repository import GdkX11  # type: ignore  # noqa: E402
except (ValueError, ImportError):
    GdkX11 = None

try:
    gi.require_version("GLibUnix", "2.0")
    from gi.repository import GLibUnix  # type: ignore  # noqa: E402

    signal_add = GLibUnix.signal_add
except (ValueError, ImportError, AttributeError):  # GLib < 2.80, or Windows (None)
    signal_add = getattr(GLib, "unix_signal_add", None)

try:
    gi.require_version("GtkSource", "4")
    from gi.repository import GtkSource  # type: ignore  # noqa: E402
except (ValueError, ImportError):
    GtkSource = None

try:  # desktop notifications (finished background jobs); not on Windows
    gi.require_version("Notify", "0.7")
    from gi.repository import Notify  # type: ignore  # noqa: E402
except (ValueError, ImportError):
    Notify = None

import api_versions  # noqa: E402
import app_control  # noqa: E402
import history  # noqa: E402
import hotkey  # noqa: E402
import ipc  # noqa: E402
import training  # noqa: E402
import workspace  # noqa: E402
from agent import (  # noqa: E402
    ATTACHMENT_NOTE, FAILED_TEXT, IMAGES_NOTE, MAX_ANSWER_CHARS, RAN_TEXT, STOPPED_NOTE, Agent, AgentError, clip,
    looks_read_only, message_text, model_infos, without_images, mcp_command, tool_summary,
)
from cli_agent import CliAgent, cli_models, command_problem  # noqa: E402
from details_logic import checkable_markup  # noqa: E402
from details_view import DetailsPanel  # noqa: E402
from dock import Dock  # noqa: E402
from dock_layout import normalize_layout  # noqa: E402
from explorer_view import ExplorerPanel  # noqa: E402
from mcp_client import McpHub, split_tool_name  # noqa: E402
from jobs import ACTIVE, FINISHED, REPORT_HEADER, USER_TEXT, Jobs, duration  # noqa: E402
from jupyter import JupyterBridge, JupyterError  # noqa: E402
from model_picker import ModelList  # noqa: E402
from config import (  # noqa: E402
    AGENT_SHORT, AUTO_RUN_LABELS, AUTO_RUN_MODES, CLI_AGENTS, CONFIG_FILE, MAIN_THREAD_KEYRING_WAIT_S, STATE_DIR,
    WINDOWS, WORKSPACE_DIR, Config, ai_problem, jupyter_problem, limit_main_thread_wait, load_config,
    migrate_secrets, model_name, read_raw_config, save_setting,
)


LOG = logging.getLogger("chem-assistent")

APP_ID = "chem-assistent"
HERE = Path(__file__).resolve().parent
ICON_FILE = HERE / "chem-assistent.svg"
PANEL_ICON = "chem-assistent-panel"  # chem-assistent-panel.svg next to this file
# The light variant of the mark, for the app's own dark prompt and header.
DARK_UI_ICON_FILE = HERE / f"{PANEL_ICON}.svg"

# Keeps the runner (a console program) from opening a console window on
# Windows. 0 elsewhere (creationflags must be 0 there).
NO_WINDOW = getattr(subprocess, "CREATE_NO_WINDOW", 0)
# _grow(then=...): how long to wait for the window's new size at most.
GROW_WAIT_MS = 1000
# The version warning waits for a running turn to end: every VERSION_NOTE_RETRY_MS, this many times.
VERSION_NOTE_RETRY_MS = 1000
VERSION_NOTE_TRIES = 120
# Continuing a conversation shows only its end: GTK lays out every wrapped
# label again at each width change, and a long history froze the window for
# seconds. About REPLAY_CHARS of text (at most REPLAY_ITEMS messages and
# notes) is shown; "Show earlier messages" adds the same amount per click. A
# saved answer longer than REPLAY_MESSAGE_CHARS shows its start and a button
# for the rest.
REPLAY_CHARS = 10000
REPLAY_ITEMS = 60
REPLAY_MESSAGE_CHARS = 2000
# The docking layout (dock.py): each panel's default zone, titles and icons.
PANELS = {"conversation": "bottom", "results": "right", "explorer": "left", "details": "center"}
PANEL_INFO = {
    "conversation": ("Conversation", "user-available-symbolic", "The chat with the assistant"),
    "results": ("Results", "view-list-symbolic", "Code to confirm, its output and the links"),
    "explorer": ("Explorer", "folder-symbolic", "The Chemotion collections and their elements"),
    "details": ("Details", "dialog-information-symbolic", "The selected elements and collections"),
}
# A changed layout is saved this long after the last change (in a thread).
SAVE_DELAY_MS = 800
# Quit waits at most this long for the last layout save.
SAVE_FLUSH_S = 3.0
# Space the conversation page's header takes of the work area (before it is laid out).
HEADER_HEIGHT_GUESS = 44
# Header icon for each auto-run mode (config.AUTO_RUN_MODES).
RUN_MODE_ICONS = {"off": "dialog-question-symbolic", "readonly": "emblem-readonly-symbolic",
                  "always": "system-run-symbolic"}
# How much of a failed GET /models the model menu shows.
MAX_MODEL_ERROR_CHARS = 120
# Two presses of the global hotkey within this time open the prompt.
HOTKEY_DOUBLE_S = 0.6
MAX_TABLE_COLUMNS = 12
# Figures from JupyterLab are scaled down to this width in the result tab.
MAX_IMAGE_WIDTH = 720
# What the model looked at with view_page: a thumbnail in the chat.
THUMBNAIL_SIZE = 240
MAX_CELL_CHARS = 120
# Tabs (code + result) kept in the panel; older finished ones are dropped.
MAX_RESULT_TABS = 10
# The Links tab's sections, in this order.
LINK_SECTIONS = ("Chemotion", "JupyterLab", "Exchange folder")
# An ipc request; a CLI agent's execute_python request carries its code.
MAX_REQUEST_BYTES = 2_000_000
# Old conversations the prompt offers to continue.
RECENT_CONVERSATIONS = 6
# Between job reports in one message (jobs.REPORT_HEADER).
REPORT_SEPARATOR = "\n\n---\n\n"
# How often the header's job menu updates the run times.
JOB_MENU_REFRESH_S = 60


CSS = b"""
/* The window is transparent around the rounded prompt box. */
.popup-window {
    background-color: transparent;
}
.prompt-box {
    background: rgba(35, 35, 35, 0.98);
    border: 1px solid rgba(255, 255, 255, 0.18);
    border-radius: 12px;
    padding: 12px;
}
.prompt-box entry {
    font-size: 15px;
    min-height: 36px;
}
.prompt-heading, .assistant-title {
    color: #ffffff;
    font-weight: bold;
    font-size: 15px;
}
.prompt-hint, .dim {
    color: #a8adb3;
    font-size: 11px;
}
.prompt-error, .request-error {
    color: #ffb4b4;
}
.assistant-main {
    background: #1e1f22;
}
.assistant-header {
    background: #26282c;
    border-bottom: 1px solid rgba(255, 255, 255, 0.08);
    padding: 4px 8px;
}
.results-heading {
    color: #ffffff;
    font-weight: bold;
    font-size: 14px;
}
.tab-state.waiting {
    color: #d6da1e;
}
.tab-state.running {
    color: #ffffff;
}
.tab-state.done {
    color: #2a9fd8;
}
.tab-state.failed {
    color: #c0505a;
}
.request-card {
    background: #2a2c30;
    border: 1px solid rgba(255, 255, 255, 0.10);
    border-radius: 10px;
    padding: 10px;
}
.request-card.waiting {
    border-color: #d6da1e;
}
.request-card.failed {
    border-color: #c0505a;
}
.request-card.done {
    border-color: #2a9fd8;
}
.request-target {
    color: #f0b35a;
    font-size: 11px;
    font-weight: bold;
}
.request-purpose {
    color: #ffffff;
    font-weight: bold;
}
.request-code, .request-output {
    font-family: monospace;
    font-size: 11px;
}
.request-status {
    color: #d0d4d8;
    font-size: 11px;
}
.chat-user {
    background: #2f4f63;
    color: #ffffff;
    border-radius: 10px;
    padding: 8px 12px;
}
.chat-assistant {
    color: #e6e6e6;
}
.attachment-chip {
    background: #2a2c30;
    border: 1px solid rgba(255, 255, 255, 0.15);
    border-radius: 12px;
    padding: 0 0 0 8px;
}
.recent-list, .recent-list row {
    background: transparent;
}
.recent-list row {
    border-radius: 6px;
    padding: 2px 6px;
}
.recent-list row:hover, .recent-list row:selected {
    background: rgba(255, 255, 255, 0.08);
}
.recent-title {
    color: #e6e6e6;
}
.chat-input text {
    background: #2a2c30;
    color: #ffffff;
}
"""


# --- helpers ---------------------------------------------------------------
def work_area() -> Gdk.Rectangle:
    display = Gdk.Display.get_default()
    monitor = display.get_primary_monitor() or display.get_monitor(0)
    return monitor.get_workarea()  # excludes the GNOME top bar


def server_time(window: Gtk.Window) -> int:
    """A timestamp the window manager accepts for focusing `window`.

    Menu activations from the top bar arrive over D-Bus without a usable
    event time, so ask the X server (XWayland) for its current time.
    """
    gdk_window = window.get_window()
    if GdkX11 is not None and gdk_window is not None and isinstance(gdk_window, GdkX11.X11Window):
        return GdkX11.x11_get_server_time(gdk_window)
    return Gtk.get_current_event_time()


def cell_text(value) -> str:
    if value is None:
        return ""
    text = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False, default=str)
    text = " ".join(text.split())
    return text if len(text) <= MAX_CELL_CHARS else text[: MAX_CELL_CHARS - 1] + "…"


def label(text: str = "", css: str | None = None, wrap: bool = True, selectable: bool = False) -> Gtk.Label:
    widget = Gtk.Label(label=text, xalign=0)
    widget.set_line_wrap(wrap)
    widget.set_line_wrap_mode(Pango.WrapMode.WORD_CHAR)
    widget.set_selectable(selectable)
    if css:
        widget.get_style_context().add_class(css)
    return widget


def icon_button(icon: str, tooltip: str, callback) -> Gtk.Button:
    button = Gtk.Button.new_from_icon_name(icon, Gtk.IconSize.BUTTON)
    button.set_relief(Gtk.ReliefStyle.NONE)
    button.set_tooltip_text(tooltip)
    button.connect("clicked", lambda *_: callback())
    return button


def _chosen(popover: Gtk.Popover, callback) -> None:
    popover.popdown()
    # Later: the callback may replace this popover (a new menu for the new state).
    GLib.idle_add(lambda: callback() and False)


def menu_popover(button: Gtk.MenuButton, rows) -> None:
    """Give `button` a popover menu. `rows`: (label, callback, active) with
    active True/False for a radio entry or None for a plain one, a label
    without callback (greyed out), or None for a separator.

    A popover, not a Gtk.Menu: on Wayland (WSLg) GDK refuses to map a menu
    while the button's tooltip is the topmost popup, and the invisible
    menu's grab then freezes the window. A popover is part of the window."""
    box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, border_width=6)
    popover = Gtk.Popover(relative_to=button)
    for row in rows:
        if row is None:
            box.pack_start(Gtk.Separator(margin_top=4, margin_bottom=4), False, False, 0)
            continue
        text, callback, active = row
        item = Gtk.ModelButton(text=text, role=Gtk.ButtonRole.NORMAL if active is None else Gtk.ButtonRole.RADIO)
        item.set_property("active", bool(active))
        item.set_sensitive(callback is not None)
        if callback is not None:
            item.connect("clicked", lambda _item, callback=callback: _chosen(popover, callback))
        box.pack_start(item, False, False, 0)
    box.show_all()
    popover.add(box)
    button.set_popover(popover)


def open_settings() -> None:
    subprocess.Popen(workspace.command("settings.py"), start_new_session=True, creationflags=NO_WINDOW)


# --- requests from the agent -------------------------------------------------
class PendingRequest:
    """One execute_python/execute_jupyter call, waiting in the agent's thread for the user."""

    def __init__(self, purpose: str, code: str, target: str = "chemotion", tool: str = "") -> None:
        self.purpose = purpose
        self.code = code
        # "chemotion", "jupyter", "job" (start_jupyter_job), "mcp" (an MCP tool;
        # code = its JSON arguments) or "mcp-add"/"mcp-remove" (code = the entry).
        self.target = target
        self.tool = tool  # target "mcp": the agent's name of the tool (mcp__<server>__<tool>)
        # Set by AssistantWindow._show_request(): code -> Execution/JupyterExecution/JobExecution.
        self.new_execution = Execution
        self.reply: dict | None = None
        self.done = threading.Event()
        # Set by the card; called on the main loop when the agent stopped waiting.
        self.on_abandoned = None
        # Auto-run, decided by AssistantWindow._show_request() on the main loop:
        # "readonly"/"always" = run without confirmation; None = wait for Run/Reject.
        # auto_reason says why auto-run was skipped (shown on the card).
        self.auto: str | None = None
        self.auto_reason = ""
        # Teaching-data capture (training.py), a side channel: the agent's tool
        # call id and function name, and the event the card fills in (None = not recorded).
        self.call_id = ""
        self.tool_name = ""
        self.event: dict | None = None

    def answer(self, ok: bool, text: str) -> None:
        if not self.done.is_set():
            self.reply = {"ok": ok, "text": text}
            self.done.set()

    def abandoned(self) -> bool:
        self.done.set()
        if self.on_abandoned is not None:
            self.on_abandoned()
        return False


class RequestServer:
    """The app's end of ipc.py: a second start of the app asks this one to
    show the prompt, hotkey.py reports a press, mcp_bridge.py brings a CLI
    agent's execute_python call and waits for the answer."""

    def __init__(self, app: ChemAssistentApp) -> None:
        self.app = app
        self.listener = ipc.Listener()

    @staticmethod
    def signal_running_instance() -> bool:
        """True if another instance runs; it was asked to show the prompt."""
        address, token = ipc.running_endpoint()
        if not address:
            return False
        try:
            with ipc.connect(address, timeout=2) as conn:
                conn.sendall(json.dumps({"type": "show", "token": token}).encode("utf-8") + b"\n")
        except OSError:
            return False
        return True

    def start(self) -> None:
        self.sock = self.listener.listen()
        threading.Thread(target=self._accept_loop, daemon=True).start()

    def close(self) -> None:
        self.listener.close()

    def _accept_loop(self) -> None:
        while True:
            try:
                conn, _ = self.sock.accept()
            except OSError:
                return  # closed on quit
            threading.Thread(target=self._serve, args=(conn,), daemon=True).start()

    def _serve(self, conn: socket.socket) -> None:
        # Runs in a thread: GTK only through GLib.idle_add.
        with conn:
            conn.settimeout(5)
            data = b""
            try:
                while len(data) < MAX_REQUEST_BYTES and not data.endswith(b"\n"):
                    chunk = conn.recv(4096)
                    if not chunk:
                        break
                    data += chunk
                request = json.loads(data.decode("utf-8"))
            except (OSError, ValueError):
                return
            if not isinstance(request, dict) or not ipc.token_ok(request, self.listener.token):
                return
            if request.get("type") == "show":
                GLib.idle_add(self.app.open_prompt)
            elif request.get("type") == "hotkey":  # hotkey.py, run by the GNOME shortcut
                GLib.idle_add(self.app.hotkey_pressed)
            elif request.get("type") in ("execute", "mcp_tools", "mcp_list"):  # mcp_bridge.py
                conn.settimeout(None)  # the user may take their time; MCP servers may start
                session = str(request.get("session") or "")
                if request["type"] == "execute":
                    answer = {"text": self.app.execute_for_bridge(
                        session, str(request.get("purpose") or ""), str(request.get("code") or ""),
                        str(request.get("target") or "chemotion"), str(request.get("tool") or ""))}
                else:
                    answer = self.app.mcp_for_bridge(session, request["type"])
                try:
                    conn.sendall(json.dumps(answer).encode("utf-8") + b"\n")
                except OSError:
                    pass  # the CLI was stopped meanwhile


# --- running confirmed code ---------------------------------------------------
class Execution:
    """Runs one snippet in chemotion_runner.py; cancel() kills it.
    `exchange`: the conversation's exchange folder (JupyterLab on), predefined
    in the snippet; a `result` is saved there too."""

    def __init__(self, code: str, exchange: Path | None = None) -> None:
        self.code = code
        self.exchange = exchange
        self.process: subprocess.Popen | None = None
        self.cancelled = False

    def run(self) -> dict:
        # Runs in a thread: no GTK calls here.
        try:
            config = load_config()
        except ValueError as exc:
            return {"ok": False, "stdout": "", "result": None, "error": str(exc)}
        request = {
            "url": config.url,
            "user": config.user,
            "password": config.password,
            "token": config.chemotion_token,
            "verify_tls": config.verify_tls,
            "code": self.code,
            "exchange": str(self.exchange) if self.exchange else None,
        }
        try:
            self.process = subprocess.Popen(
                workspace.command("chemotion_runner.py", console=True),
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                encoding="utf-8",
                cwd=str(WORKSPACE_DIR if WORKSPACE_DIR.is_dir() else HERE),
                start_new_session=True,
                creationflags=NO_WINDOW,
            )
            stdout, stderr = self.process.communicate(json.dumps(request), timeout=config.execution_timeout)
        except subprocess.TimeoutExpired:
            self.process.kill()
            self.process.communicate()
            return {"ok": False, "stdout": "", "result": None,
                    "error": f"Stopped after {config.execution_timeout} s (execution_timeout)."}
        except OSError as exc:
            return {"ok": False, "stdout": "", "result": None, "error": f"Could not start the runner: {exc}"}
        if self.cancelled:
            return {"ok": False, "stdout": "", "result": None, "error": "Cancelled by the user."}
        try:
            outcome = json.loads(stdout)
        except ValueError:
            detail = (stderr or stdout or "").strip()[-3000:]
            return {"ok": False, "stdout": "", "result": None,
                    "error": f"The runner ended unexpectedly (exit code {self.process.returncode}).\n{detail}"}
        if self.exchange is not None and outcome.get("ok") and outcome.get("result") is not None:
            path = free_name(self.exchange, "chemotion_result_{}.json")
            try:
                path.write_text(json.dumps(outcome["result"], ensure_ascii=False, indent=1), encoding="utf-8")
                outcome["saved"] = [path.name]
                outcome["exchange"] = str(self.exchange)
            except OSError as exc:
                LOG.warning("Could not save the result in %s: %s", self.exchange, exc)
        return outcome

    def cancel(self) -> None:
        self.cancelled = True
        if self.process is not None and self.process.poll() is None:
            self.process.kill()


def free_name(folder: Path, pattern: str) -> Path:
    """The first folder/pattern.format(n), n = 1, 2, ..., that does not exist."""
    folder.mkdir(parents=True, exist_ok=True)
    number = 1
    while (folder / pattern.format(number)).exists():
        number += 1
    return folder / pattern.format(number)


class JupyterExecution:
    """Runs one snippet in the conversation's JupyterLab kernel (jupyter.py);
    the same interface as Execution. Figures are saved in the exchange folder."""

    def __init__(self, code: str, purpose: str, bridge: JupyterBridge) -> None:
        self.code = code
        self.purpose = purpose
        self.bridge = bridge
        self.cancel_event = threading.Event()

    def run(self) -> dict:
        # Runs in a thread: no GTK calls here.
        try:
            timeout = load_config().execution_timeout
        except ValueError:
            timeout = 300
        try:
            outcome = self.bridge.run(self.code, self.purpose, timeout, self.cancel_event)
        except JupyterError as exc:
            return {"ok": False, "stdout": "", "result": None, "error": str(exc)}
        except Exception as exc:  # a bug must not leave the card running forever
            LOG.exception("JupyterLab run failed")
            return {"ok": False, "stdout": "", "result": None, "error": f"{type(exc).__name__}: {exc}"}
        figures = []
        for image in outcome.get("images") or []:
            path = free_name(self.bridge.local_dir, "figure_{}.png")
            try:
                path.write_bytes(base64.b64decode(image))
                figures.append(path)
            except (OSError, ValueError) as exc:
                LOG.warning("Could not save a figure: %s", exc)
        if figures:
            self.bridge.mark_local(figures)
        outcome["figures"] = [path.name for path in figures]
        outcome["exchange"] = str(self.bridge.local_dir)
        return outcome

    def cancel(self) -> None:
        self.cancel_event.set()


class JobExecution:
    """Starts a background job in JupyterLab (jobs.py); the same interface as
    Execution. Only the start runs here; the report arrives later."""

    def __init__(self, code: str, purpose: str, bridge: JupyterBridge, jobs: Jobs, conversation: str) -> None:
        self.code = code
        self.purpose = purpose
        self.bridge = bridge
        self.jobs = jobs
        self.conversation = conversation

    def run(self) -> dict:
        # Runs in a thread: no GTK calls here.
        try:
            job = self.jobs.start_job(self.bridge, self.conversation, self.code, self.purpose)
        except JupyterError as exc:
            return {"ok": False, "stdout": "", "result": None, "error": str(exc)}
        except Exception as exc:
            LOG.exception("Starting a JupyterLab job failed")
            return {"ok": False, "stdout": "", "result": None, "error": f"{type(exc).__name__}: {exc}"}
        return {"ok": True, "stdout": "", "result": None, "error": "", "job": job["id"],
                "notebook_url": job["notebook_url"], "uploaded": job["uploaded"], "notes": job["notes"],
                "exchange": str(self.bridge.local_dir)}

    def cancel(self) -> None:
        pass  # starting takes seconds; the job menu cancels the job itself


class McpExecution:
    """One confirmed MCP action (mcp_client.McpHub: a tool call, adding or
    removing a server); the same interface as Execution. `action(code,
    cancelled)` returns the outcome."""

    def __init__(self, code: str, action) -> None:
        self.code = code
        self.action = action
        self.cancel_event = threading.Event()

    def run(self) -> dict:
        # Runs in a thread: no GTK calls here.
        try:
            return self.action(self.code, self.cancel_event)
        except Exception as exc:  # a bug must not leave the card running forever
            LOG.exception("MCP action failed")
            return {"ok": False, "stdout": "", "result": None, "error": f"{type(exc).__name__}: {exc}"}

    def cancel(self) -> None:
        self.cancel_event.set()


# What a card says per target (PendingRequest.target): default purpose, the
# tag in its head, the Run button and its tooltip, what is being confirmed.
TARGETS = {
    "chemotion": ("Run code against Chemotion", "", "Run", "Run this code against Chemotion", "code"),
    "jupyter": ("Run code in JupyterLab", "JupyterLab", "Run", "Run this code in JupyterLab", "code"),
    "job": ("Start a background job in JupyterLab", "JupyterLab job", "Run",
            "Start this code as a background job in JupyterLab", "code"),
    "mcp": ("Call an MCP tool", "MCP", "Call", "Call the tool with these arguments", "tool call"),
    "mcp-add": ("Add an MCP server", "MCP setup", "Add server",
                "Start this server, and save it in the settings if it works", "change"),
    "mcp-remove": ("Remove an MCP server", "MCP setup", "Remove server",
                   "Remove this server from the settings", "change"),
}
MCP_TARGETS = ("mcp", "mcp-add", "mcp-remove")
# The agent's function name per target (teaching data); "mcp" calls carry their own.
TOOL_NAMES = {"chemotion": "execute_python", "jupyter": "execute_jupyter", "job": "start_jupyter_job",
              "mcp-add": "add_mcp_server", "mcp-remove": "remove_mcp_server"}


# --- result widgets ----------------------------------------------------------
def open_url(url: str) -> None:
    if not webbrowser.open_new_tab(url):
        LOG.warning("No browser to open %s", url)


def table_widget(columns: list[str], rows: list[list[str]], urls: list[str] | None = None) -> Gtk.Widget:
    """A sortable table; rows with a URL open it in the browser when clicked."""
    urls = urls or [""] * len(rows)
    url_column = len(columns)
    store = Gtk.ListStore(*([str] * (len(columns) + 2)))  # + URL, + link icon name
    for row, url in zip(rows, urls):
        store.append(row + [url, "web-browser-symbolic" if url else ""])
    view = Gtk.TreeView(model=store)
    view.set_enable_search(False)
    view.set_grid_lines(Gtk.TreeViewGridLines.BOTH)
    if any(urls):
        icon = Gtk.TreeViewColumn("", Gtk.CellRendererPixbuf(), icon_name=url_column + 1)
        view.append_column(icon)
        view.set_activate_on_single_click(True)
        view.set_tooltip_text("Click a row to open it in Chemotion")
        view.connect("row-activated", lambda tree, path, _column: (
            store[path][url_column] and open_url(store[path][url_column])))
    for index, name in enumerate(columns):
        renderer = Gtk.CellRendererText()
        renderer.set_property("ellipsize", Pango.EllipsizeMode.END)
        column = Gtk.TreeViewColumn(name.replace("_", "__"), renderer, text=index)
        column.set_resizable(True)
        column.set_sort_column_id(index)
        column.set_min_width(60)
        view.append_column(column)
    scroller = Gtk.ScrolledWindow()
    scroller.set_policy(Gtk.PolicyType.AUTOMATIC, Gtk.PolicyType.AUTOMATIC)
    scroller.set_shadow_type(Gtk.ShadowType.IN)
    scroller.set_min_content_height(min(len(rows) + 1, 14) * 26 + 6)
    scroller.add(view)
    return scroller


def result_widget(value) -> Gtk.Widget:
    """A table for lists of dicts and dicts, text for everything else. Dicts with
    a "url" (chemotion_runner gives one to every element) are clickable rows."""
    if isinstance(value, dict) and isinstance(value.get("url"), str):
        value = [value]  # a single element: one clickable row
    if isinstance(value, list) and value and all(isinstance(item, dict) for item in value):
        columns: list[str] = []
        for item in value:
            for key in item:
                if key != "url" and key not in columns and len(columns) < MAX_TABLE_COLUMNS:
                    columns.append(key)
        rows = [[cell_text(item.get(key)) for key in columns] for item in value]
        urls = [item["url"] if isinstance(item.get("url"), str) else "" for item in value]
        return table_widget(columns, rows, urls)
    if isinstance(value, dict) and any(isinstance(item, (dict, list)) and item for item in value.values()):
        # e.g. {"samples": [...], "reactions": [...]}: one section per entry
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
        scalars = {key: item for key, item in value.items() if not (isinstance(item, (dict, list)) and item)}
        if scalars:
            box.pack_start(result_widget(scalars), False, False, 0)
        for key, item in value.items():
            if key not in scalars:
                box.pack_start(label(str(key), "dim"), False, False, 0)
                box.pack_start(result_widget(item), False, False, 0)
        return box
    if isinstance(value, dict) and value:
        return table_widget(["Key", "Value"], [[str(key), cell_text(item)] for key, item in value.items()])
    if isinstance(value, list) and value and not any(isinstance(item, (dict, list)) for item in value):
        return table_widget(["Value"], [[cell_text(item)] for item in value])
    text = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False, indent=2, default=str)
    return text_block(text)


def result_links(value, found: list[tuple[str, str]] | None = None) -> list[tuple[str, str]]:
    """(text, url) of every element in a result: the dicts with a "url"."""
    found = [] if found is None else found
    if isinstance(value, dict):
        if isinstance(value.get("url"), str) and value["url"]:
            parts = []
            for key in ("short_label", "name", "label", "element_type"):
                text = str(value.get(key) or "")
                if text and text not in parts:
                    parts.append(text)
            found.append((" · ".join(parts) or value["url"], value["url"]))
        for item in value.values():
            if isinstance(item, (dict, list)):
                result_links(item, found)
    elif isinstance(value, list):
        for item in value:
            result_links(item, found)
    return found


def image_widget(data: str) -> Gtk.Widget | None:
    """A base64 PNG (a JupyterLab figure), at most MAX_IMAGE_WIDTH wide."""
    from gi.repository import GdkPixbuf  # type: ignore

    try:
        loader = GdkPixbuf.PixbufLoader.new_with_type("png")
        loader.write(base64.b64decode(data))
        loader.close()
        pixbuf = loader.get_pixbuf()
    except (GLib.Error, ValueError):
        return None
    if pixbuf is None:
        return None
    if pixbuf.get_width() > MAX_IMAGE_WIDTH:
        height = round(pixbuf.get_height() * MAX_IMAGE_WIDTH / pixbuf.get_width())
        pixbuf = pixbuf.scale_simple(MAX_IMAGE_WIDTH, height, GdkPixbuf.InterpType.BILINEAR)
    image = Gtk.Image.new_from_pixbuf(pixbuf)
    image.set_halign(Gtk.Align.START)
    return image


def thumbnail_widget(data: bytes, path: str) -> Gtk.Widget | None:
    """A view_page image (PNG/JPEG/...) at most THUMBNAIL_SIZE large; a click
    opens the file it shows."""
    from gi.repository import GdkPixbuf  # type: ignore

    try:
        loader = GdkPixbuf.PixbufLoader()
        loader.write(data)
        loader.close()
        pixbuf = loader.get_pixbuf()
    except GLib.Error:
        return None
    if pixbuf is None:
        return None
    scale = min(1.0, THUMBNAIL_SIZE / max(pixbuf.get_width(), pixbuf.get_height()))
    if scale < 1.0:
        pixbuf = pixbuf.scale_simple(max(1, round(pixbuf.get_width() * scale)),
                                     max(1, round(pixbuf.get_height() * scale)), GdkPixbuf.InterpType.BILINEAR)
    button = Gtk.Button()
    button.set_relief(Gtk.ReliefStyle.NONE)
    button.set_halign(Gtk.Align.START)
    button.add(Gtk.Image.new_from_pixbuf(pixbuf))
    button.set_tooltip_text(f"Open {Path(path).name}")
    button.connect("clicked", lambda *_: open_url(Path(path).as_uri()))
    return button


def link_row(text: str, tooltip: str, target: str) -> Gtk.Widget:
    """A flat button that opens `target` (a URL or file URI) on click."""
    button = Gtk.Button(label=text)
    button.set_relief(Gtk.ReliefStyle.NONE)
    button.set_halign(Gtk.Align.START)
    # A long name must not widen the panel (the tooltip has the whole text).
    button.get_child().set_ellipsize(Pango.EllipsizeMode.END)
    button.set_tooltip_text(tooltip)
    button.connect("clicked", lambda *_: open_url(target))
    return button


def exchanged_files(outcome: dict) -> list[Path]:
    """The files of one run in the exchange folder (figures, saved, uploaded,
    downloaded), each once; the result page and the Links tab show them."""
    folder = outcome.get("exchange")
    if not folder:
        return []
    names: list[str] = []
    for key in ("figures", "saved", "uploaded", "downloaded"):
        names += [name for name in outcome.get(key) or [] if name not in names]
    return [Path(folder) / name for name in names]


def exchange_section(box: Gtk.Box, outcome: dict) -> None:
    """Figures, exchanged files and the notebook link of one run (JupyterLab on)."""
    for data in outcome.get("images") or []:
        image = image_widget(data)
        if image is not None:
            box.pack_start(image, False, False, 0)
    paths = exchanged_files(outcome)
    if paths:
        box.pack_start(label("Files in the exchange folder", "dim"), False, False, 0)
        for path in paths:
            box.pack_start(link_row(path.name, str(path), path.as_uri()), False, False, 0)
    for note in outcome.get("notes") or []:
        box.pack_start(label(note, "dim", selectable=True), False, False, 0)
    if outcome.get("notebook_url"):
        box.pack_start(link_row("Open the notebook in JupyterLab", outcome["notebook_url"],
                                outcome["notebook_url"]), False, False, 0)


def result_page(stdout: str, error: str, result, outcome: dict | None = None) -> Gtk.Widget:
    """The content of one result tab: printed output, error, `result`, and
    with JupyterLab figures and exchanged files (`outcome`)."""
    box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6, border_width=10)
    if (outcome or {}).get("job"):
        box.pack_start(label(f"Background job {outcome['job']} started. It runs on in JupyterLab (the job "
                             "menu in the header shows it); the assistant continues when it ends.", "dim"),
                       False, False, 0)
    if stdout.strip():
        box.pack_start(label("Output", "dim"), False, False, 0)
        box.pack_start(text_block(stdout.rstrip()), False, False, 0)
    if error:
        block = text_block(error.rstrip(), "request-error")
        block.get_style_context().add_class("request-output")
        box.pack_start(block, False, False, 0)
    if result is not None:
        row = Gtk.Box(spacing=8)
        row.pack_start(label("Result", "dim"), True, True, 0)
        copy = Gtk.Button(label="Copy JSON")
        copy.set_relief(Gtk.ReliefStyle.NONE)
        copy.connect("clicked", lambda *_: Gtk.Clipboard.get(Gdk.SELECTION_CLIPBOARD).set_text(
            json.dumps(result, ensure_ascii=False, indent=2), -1))
        row.pack_end(copy, False, False, 0)
        box.pack_start(row, False, False, 0)
        box.pack_start(result_widget(result), False, False, 0)
    exchange_section(box, outcome or {})
    if not box.get_children():
        box.pack_start(label("Nothing was printed and `result` was not set.", "dim"), False, False, 0)
    scroller = Gtk.ScrolledWindow()
    scroller.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
    scroller.add(box)
    return scroller


def text_block(text: str, css: str = "request-output") -> Gtk.Widget:
    widget = label(clip(text, 100000), css, wrap=True, selectable=True)
    widget.set_valign(Gtk.Align.START)
    return widget


def code_editor(code: str, language_id: str = "python") -> tuple[Gtk.Widget, Gtk.TextView]:
    if GtkSource is not None:
        buffer = GtkSource.Buffer()
        manager = GtkSource.LanguageManager.get_default()
        language = (manager.get_language("json") if language_id == "json" else
                    manager.get_language("python3") or manager.get_language("python"))
        if language is not None:
            buffer.set_language(language)
        scheme = GtkSource.StyleSchemeManager.get_default().get_scheme("oblivion")
        if scheme is not None:
            buffer.set_style_scheme(scheme)
        view = GtkSource.View(buffer=buffer)
        view.set_show_line_numbers(True)
        view.set_tab_width(4)
        view.set_insert_spaces_instead_of_tabs(True)
        view.set_auto_indent(True)
    else:
        view = Gtk.TextView()
    view.get_buffer().set_text(code)
    view.set_monospace(True)
    view.set_wrap_mode(Gtk.WrapMode.NONE)
    view.set_left_margin(6)
    view.set_top_margin(4)
    view.set_bottom_margin(4)
    view.get_style_context().add_class("request-code")
    scroller = Gtk.ScrolledWindow()
    scroller.set_policy(Gtk.PolicyType.AUTOMATIC, Gtk.PolicyType.AUTOMATIC)
    scroller.set_shadow_type(Gtk.ShadowType.IN)
    lines = code.count("\n") + 1
    scroller.set_min_content_height(min(max(lines, 3), 22) * 17 + 10)
    scroller.add(view)
    return scroller, view


class RequestCard(Gtk.Box):
    """One snippet: editable until the user runs or rejects it. Its output goes
    below it in its tab through `on_result(card, page)`."""

    def __init__(self, number: int, pending: PendingRequest, on_state_change, on_result) -> None:
        super().__init__(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        self.number = number
        self.pending = pending
        self.on_state_change = on_state_change
        self.on_result = on_result
        self.execution: Execution | JupyterExecution | None = None
        self.outcome: dict = {}  # of the run, for the Links tab
        self.state = "waiting"
        pending.on_abandoned = self._on_abandoned
        self.get_style_context().add_class("request-card")
        self.get_style_context().add_class("waiting")

        head = Gtk.Box(spacing=8)
        head.pack_start(label(f"#{number}", "dim", wrap=False), False, False, 0)
        default, tag, run_label, run_tooltip, self.noun = TARGETS.get(pending.target, TARGETS["chemotion"])
        if pending.target == "mcp":
            tag = f"MCP · {split_tool_name(pending.tool)[0]}"
        purpose = label(pending.purpose or default, "request-purpose")
        head.pack_start(purpose, True, True, 0)
        if tag:
            head.pack_end(label(tag, "request-target", wrap=False), False, False, 0)
        if pending.auto:
            # pack_end: goes left of the time below.
            head.pack_end(label("auto · read-only" if pending.auto == "readonly" else "auto-run",
                                "dim", wrap=False), False, False, 0)
        head.pack_end(label(time.strftime("%H:%M:%S"), "dim", wrap=False), False, False, 0)
        self.pack_start(head, False, False, 0)

        editor, self.view = code_editor(pending.code, "json" if pending.target in MCP_TARGETS else "python")
        if pending.auto:
            self.view.set_editable(False)  # the code runs as it arrived
        self.view.connect("key-press-event", self._on_code_key)
        self.pack_start(editor, False, False, 0)

        self.actions = Gtk.Box(spacing=8)
        self.reason = Gtk.Entry(hexpand=True)
        self.reason.set_placeholder_text("Reason for rejecting (optional, sent to the assistant)")
        self.reason.connect("activate", lambda *_: self.reject())
        self.actions.pack_start(self.reason, True, True, 0)
        reject = Gtk.Button(label="Reject")
        reject.get_style_context().add_class("destructive-action")
        reject.connect("clicked", lambda *_: self.reject())
        self.actions.pack_start(reject, False, False, 0)
        self.run_button = Gtk.Button(label=run_label)
        self.run_button.get_style_context().add_class("suggested-action")
        self.run_button.set_tooltip_text(run_tooltip + " (Ctrl+Enter in the editor)")
        self.run_button.connect("clicked", lambda *_: self.run())
        self.actions.pack_start(self.run_button, False, False, 0)
        self.pack_start(self.actions, False, False, 0)

        status_row = Gtk.Box(spacing=8)
        self.spinner = Gtk.Spinner()
        self.spinner.set_no_show_all(True)
        status_row.pack_start(self.spinner, False, False, 0)
        if pending.auto:
            waiting = f"Auto-run: this {self.noun} runs without your confirmation."
        elif pending.auto_reason:
            waiting = (f"Waiting for your confirmation (auto-run skipped: {pending.auto_reason}). "
                       f"Nothing runs before you click {run_label}.")
        else:
            waiting = f"Waiting for your confirmation. Nothing runs before you click {run_label}."
        self.status = label(waiting, "request-status")
        status_row.pack_start(self.status, True, True, 0)
        self.cancel_button = Gtk.Button(label="Cancel")
        self.cancel_button.set_no_show_all(True)
        self.cancel_button.connect("clicked", lambda *_: self.execution and self.execution.cancel())
        status_row.pack_end(self.cancel_button, False, False, 0)
        self.pack_start(status_row, False, False, 0)

    @property
    def code(self) -> str:
        buffer = self.view.get_buffer()
        return buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False)

    def focus_code(self) -> None:
        self.run_button.grab_focus()

    def _set_state(self, state: str, text: str) -> None:
        context = self.get_style_context()
        context.remove_class(self.state)
        context.add_class(state)
        self.state = state
        self.status.set_text(text)
        self.on_state_change()

    def _lock(self) -> None:
        self.view.set_editable(False)
        self.actions.hide()

    def _on_code_key(self, _widget, event) -> bool:
        if event.keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter) and event.state & Gdk.ModifierType.CONTROL_MASK:
            self.run()
            return True
        return False

    def reject(self, reason: str | None = None) -> None:
        if self.state != "waiting":
            return
        reason = (reason if reason is not None else self.reason.get_text()).strip()
        self._lock()
        if self.pending.event is not None:
            training.decide(self.pending.event, "rejected", reject_reason=reason)
        self._set_state("failed", f"Rejected{': ' + reason if reason else ''}. The {self.noun} did not run.")
        self.pending.answer(
            False,
            f"The user rejected the {self.noun}; it did not run. "
            + (f"Reason: {reason}" if reason else "No reason was given; ask the user what to do instead."),
        )

    def run(self) -> None:
        if self.state != "waiting":
            return
        code = self.code
        if not code.strip():
            return
        self._lock()
        self._set_state("running", "Running…")
        self.spinner.show()
        self.spinner.start()
        self.cancel_button.show()
        self.execution = self.pending.new_execution(code)
        started = time.monotonic()

        def worker() -> None:
            outcome = self.execution.run()
            GLib.idle_add(self._finish, code, outcome, time.monotonic() - started)

        threading.Thread(target=worker, daemon=True).start()

    def _finish(self, code: str, outcome: dict, elapsed: float) -> bool:
        self.spinner.stop()
        self.spinner.hide()
        self.cancel_button.hide()
        ok = bool(outcome.get("ok"))
        stdout = str(outcome.get("stdout") or "")
        error = str(outcome.get("error") or "")
        result = outcome.get("result")

        self.outcome = outcome
        if self.pending.event is not None:
            decision = "auto" if self.pending.auto else "edited" if code != self.pending.code else "run"
            training.decide(self.pending.event, decision, executed_code=code, ok=ok, error=error[:500],
                            duration_s=round(elapsed, 3), auto_mode=self.pending.auto or "")
        self.on_result(self, result_page(stdout, error, result if ok else None, outcome))

        abandoned = self.pending.done.is_set() and self.pending.reply is None
        note = " The assistant had stopped waiting, so it did not get this output." if abandoned else ""
        if ok and outcome.get("job"):
            self._set_state("done", f"Started background job {outcome['job']}; it runs in JupyterLab.{note}")
        elif ok:
            self._set_state("done", f"Ran in {elapsed:.1f} s.{note}")
        else:
            self._set_state("failed", f"Failed after {elapsed:.1f} s.{note}")
        self.pending.answer(ok, self._answer_text(code, ok, stdout, error, result, outcome))
        return False

    def _mcp_answer_text(self, code: str, ok: bool, stdout: str, error: str, result) -> str:
        parts = []
        if code != self.pending.code:
            parts.append(f"The user edited the JSON before confirming it. This was used:\n```json\n{code}\n```")
        if self.pending.target != "mcp":
            parts.append(stdout if ok else f"Failed: {error}")
            return clip("\n\n".join(parts))
        parts.append("The tool call succeeded." if ok else f"The tool call failed:\n{error}")
        if ok:
            parts.append(f"Output:\n{stdout}" if stdout.strip() else "The tool returned no text.")
            if result is not None:
                parts.append("Structured result: " + json.dumps(result, ensure_ascii=False, indent=1, default=str))
        parts.append("The user sees this output in the result panel.")
        return clip("\n\n".join(parts))

    def _answer_text(self, code: str, ok: bool, stdout: str, error: str, result, outcome: dict) -> str:
        if self.pending.target in MCP_TARGETS:
            return self._mcp_answer_text(code, ok, stdout, error, result)
        parts = []
        jupyter = self.pending.target in ("jupyter", "job")
        if code != self.pending.code:
            parts.append(f"The user edited the code before running it. This code ran:\n```python\n{code}\n```")
        if outcome.get("new_kernel"):
            parts.append("The JupyterLab kernel is new (restarted): variables of earlier runs are gone.")
        if ok and outcome.get("job"):
            parts.append(f"Background job {outcome['job']} started in a kernel of its own and runs on. "
                         "Do not wait or poll: end your answer now (tell the user what runs). When it ends, "
                         "a message with its outcome, printed output and new files arrives.")
        else:
            parts.append(RAN_TEXT if ok else f"{FAILED_TEXT}\n{error}")
        if stdout.strip():
            parts.append(f"Printed output:\n{stdout}")
        if ok and not outcome.get("job"):
            if jupyter:
                parts.append("Value of the last expression: " + (str(result) if result is not None else "none"))
            elif result is None:
                parts.append("`result` was not set.")
            else:
                parts.append("result = " + json.dumps(result, ensure_ascii=False, indent=1, default=str))
        exchanged = [
            ("Figures the user saw, saved in `exchange`", outcome.get("figures")),
            ("Saved in `exchange`", outcome.get("saved")),
            ("Sent from `exchange` to JupyterLab", outcome.get("uploaded")),
            ("New or changed in `exchange` from JupyterLab", outcome.get("downloaded")),
        ]
        parts.extend(f"{title}: {', '.join(names)}" for title, names in exchanged if names)
        parts.extend(outcome.get("notes") or [])
        parts.append("The user sees this output in the result panel.")
        return clip("\n\n".join(parts))

    def _on_abandoned(self) -> None:
        if self.state == "waiting":
            self._lock()
            self._set_state("failed", "Not run: the assistant was stopped.")
        elif self.state == "running" and self.pending.auto and self.execution is not None:
            # Auto-run was going while the agent stopped; nothing listens any more.
            self.execution.cancel()

    def close(self) -> None:
        """The conversation ends: answer the agent if it still waits."""
        if self.state == "waiting":
            self.reject("The user closed the conversation.")
        elif self.execution is not None:
            self.execution.cancel()


class BottomFollower:
    """Keeps a scrolled window at the bottom while content arrives, unless the
    user scrolled up. "changed" fires once new content is allocated."""

    def __init__(self, scroller: Gtk.ScrolledWindow) -> None:
        self.active = True
        adjustment = scroller.get_vadjustment()
        adjustment.connect("changed", self._on_changed)
        adjustment.connect("value-changed", self._on_scrolled)

    def _on_changed(self, adjustment: Gtk.Adjustment) -> None:
        if self.active:
            adjustment.set_value(adjustment.get_upper() - adjustment.get_page_size())

    def _on_scrolled(self, adjustment: Gtk.Adjustment) -> None:
        self.active = adjustment.get_value() >= adjustment.get_upper() - adjustment.get_page_size() - 20


class ResultsPanel(Gtk.Box):
    """One tab per snippet: its code to confirm on top and, once it ran, its
    output below. Tabs of waiting or running code stay; at most
    MAX_RESULT_TABS are kept. "Links" collects every link the conversation
    showed (Chemotion elements, JupyterLab notebooks, exchanged files); it
    appears with the first link and is never dropped. (The Explorer is a panel
    of its own in the dock.)"""

    def __init__(self) -> None:
        super().__init__(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self.cards: list[RequestCard] = []
        self.count = 0
        # Per card: its tab page, the state dot and the close button in its tab.
        self.pages: dict[RequestCard, Gtk.Paned] = {}
        self.tab_parts: dict[RequestCard, tuple[Gtk.Label, Gtk.Widget]] = {}
        self.links_page: Gtk.Widget | None = None  # the Links tab, made with the first link
        self.links_label: Gtk.Label | None = None
        self.link_sections: dict[str, Gtk.Box] = {}
        self.link_urls: set[str] = set()

        head = Gtk.Box(spacing=8, border_width=10)
        head.pack_start(label("Results", "results-heading", wrap=False), False, False, 0)
        self.counter = label("", "dim", wrap=False)
        head.pack_start(self.counter, False, False, 0)
        self.pack_start(head, False, False, 0)

        self.empty = label(
            "Code the assistant wants to run against Chemotion appears here.\n"
            "You can read and edit it, then Run or Reject it. Nothing runs without your confirmation.",
            "dim",
        )
        self.empty.set_margin_start(10)
        self.empty.set_margin_end(10)
        self.empty.set_margin_bottom(8)
        # Hidden with the first code tab; a show_all() of the window (when a
        # conversation is continued) must not bring it back.
        self.empty.set_no_show_all(True)
        self.empty.show()
        self.pack_start(self.empty, False, False, 0)

        self.tabs = Gtk.Notebook()
        self.tabs.set_scrollable(True)
        self.tabs.set_no_show_all(True)  # shown with the first tab
        self.pack_start(self.tabs, True, True, 0)

    def add_request(self, pending: PendingRequest) -> RequestCard:
        self.empty.hide()
        self.count += 1
        card = RequestCard(self.count, pending, self._update_counter, self._add_result)
        card.set_margin_start(10)
        card.set_margin_end(10)
        card.set_margin_top(10)
        card.set_margin_bottom(10)
        card.set_valign(Gtk.Align.START)  # its natural height, not the whole tab
        self.cards.append(card)
        code = Gtk.ScrolledWindow()
        code.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        code.add(card)
        page = Gtk.Paned(orientation=Gtk.Orientation.VERTICAL)
        page.pack1(code, True, False)
        self.pages[card] = page
        page.show_all()
        self.tabs.show()
        self.tabs.set_current_page(self.tabs.append_page(page, self._tab_label(card)))
        self._prune()
        self._update_counter()
        if pending.auto:
            GLib.idle_add(card.run)  # auto-run: start as soon as the card is on screen
        else:
            card.focus_code()
        return card

    def add_link(self, section: str, text: str, url: str, source: str = "") -> None:
        """A link in the Links tab (section one of LINK_SECTIONS), once per URL."""
        if not url or url in self.link_urls:
            return
        if self.links_page is None:
            self._build_links_tab()
        self.link_urls.add(url)
        row = Gtk.Box(spacing=8)
        row.pack_start(link_row(text, url, url), False, False, 0)
        if source:
            hint = label(source, "dim", wrap=False)
            hint.set_ellipsize(Pango.EllipsizeMode.END)
            row.pack_start(hint, True, True, 0)
        box = self.link_sections[section]
        box.pack_start(row, False, False, 0)
        box.set_no_show_all(False)
        box.show_all()
        self.links_label.set_text(f"Links ({len(self.link_urls)})")

    def _build_links_tab(self) -> None:
        content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=12, border_width=10)
        for name in LINK_SECTIONS:
            box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
            box.pack_start(label(name, "dim"), False, False, 0)
            box.set_no_show_all(True)  # shown with its first link
            content.pack_start(box, False, False, 0)
            self.link_sections[name] = box
        scroller = Gtk.ScrolledWindow()
        scroller.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        scroller.add(content)
        tab = Gtk.Box(spacing=4)
        tab.pack_start(Gtk.Image.new_from_icon_name("web-browser-symbolic", Gtk.IconSize.MENU), False, False, 0)
        self.links_label = label("Links", wrap=False)
        tab.pack_start(self.links_label, False, False, 0)
        tab.set_tooltip_text("Every link of this conversation: Chemotion elements, JupyterLab notebooks, files")
        tab.show_all()
        scroller.show_all()
        self.links_page = scroller
        current = self.tabs.get_nth_page(self.tabs.get_current_page())
        self.tabs.show()
        self.tabs.insert_page(scroller, tab, 0)  # Links stays the first tab
        if current is not None:
            self.tabs.set_current_page(self.tabs.page_num(current))

    def _collect_links(self, card: RequestCard) -> None:
        """The links one run showed, into the Links tab."""
        outcome = card.outcome
        source = f"#{card.number} {card.pending.purpose}".strip()
        if outcome.get("ok") and card.pending.target == "chemotion":
            for text, url in result_links(outcome.get("result")):
                self.add_link("Chemotion", text, url, source)
        if outcome.get("notebook_url"):
            text = (f"Job notebook: {card.pending.purpose or outcome['job']}" if outcome.get("job")
                    else "Notebook of this conversation")
            self.add_link("JupyterLab", text, outcome["notebook_url"], source)
        for path in exchanged_files(outcome):
            self.add_link("Exchange folder", path.name, path.as_uri(), source)

    def _tab_label(self, card: RequestCard) -> Gtk.Widget:
        title = card.pending.purpose or "Code"
        tab = Gtk.Box(spacing=4)
        dot = label("●", "tab-state", wrap=False)
        tab.pack_start(dot, False, False, 0)
        text = label(f"#{card.number} {title}", wrap=False)
        text.set_ellipsize(Pango.EllipsizeMode.END)
        text.set_width_chars(min(len(text.get_text()), 22))
        text.set_max_width_chars(22)
        tab.pack_start(text, True, True, 0)
        close = icon_button("window-close-symbolic", "Close this tab", lambda: self._remove(card))
        close.set_no_show_all(True)  # only once the code is decided and ran or failed
        tab.pack_start(close, False, False, 0)
        tab.set_tooltip_text(title)
        self.tab_parts[card] = (dot, close)
        self._update_tab(card)
        tab.show_all()
        return tab

    def _update_tab(self, card: RequestCard) -> None:
        dot, close = self.tab_parts[card]
        context = dot.get_style_context()
        for state in ("waiting", "running", "done", "failed"):
            context.remove_class(state)
        context.add_class(card.state)
        dot.set_tooltip_text({"waiting": "Waiting for your confirmation", "running": "Running",
                              "done": "Ran", "failed": "Failed or not run"}.get(card.state, card.state))
        close.set_visible(card.state not in ("waiting", "running"))

    def _remove(self, card: RequestCard) -> None:
        page = self.pages.pop(card, None)
        self.tab_parts.pop(card, None)
        if page is not None:
            self.tabs.remove_page(self.tabs.page_num(page))
        if card in self.cards:
            self.cards.remove(card)
        if not self.cards:
            self.empty.show()

    def _prune(self) -> None:
        """Drop the oldest finished tabs above MAX_RESULT_TABS; waiting or
        running code stays. Only when a card is added, never on a state
        change: the tab that just finished must stay for the user to read."""
        finished = [card for card in self.cards if card.state not in ("waiting", "running")]
        while len(self.pages) > MAX_RESULT_TABS and finished:
            self._remove(finished.pop(0))

    def _add_result(self, card: RequestCard, page: Gtk.Widget) -> None:
        """The output goes below the card's code, in the same tab."""
        self._collect_links(card)
        paned = self.pages.get(card)
        if paned is None:
            return
        page.show_all()
        paned.pack2(page, True, False)
        # The code keeps its natural height, at most half of the tab.
        code_height = card.get_preferred_height()[1] + 20
        paned.set_position(min(code_height, int(self.tabs.get_allocated_height() * 0.5)))

    def waiting(self) -> int:
        return sum(card.state == "waiting" for card in self.cards)

    def _update_counter(self) -> None:
        for card in self.tab_parts:
            self._update_tab(card)
        count = self.waiting()
        self.counter.set_text(f"· {count} waiting for confirmation" if count else "")
        window = self.get_toplevel()
        if isinstance(window, Gtk.Window):
            window.set_urgency_hint(bool(count) and not window.is_active())

    def close(self) -> None:
        for card in self.cards:
            card.close()


# --- the chat --------------------------------------------------------------------
def inline_markup(text: str) -> str:
    """`code`, **bold** and [links](https://...) of one Markdown line as Pango markup."""
    parts = []
    for index, part in enumerate(re.split(r"(`[^`]+`)", text)):
        if index % 2:
            parts.append(f"<tt>{GLib.markup_escape_text(part[1:-1])}</tt>")
            continue
        part = GLib.markup_escape_text(part)
        part = re.sub(r"\*\*(.+?)\*\*", r"<b>\1</b>", part)
        part = re.sub(r"\[([^\]]+)\]\((https?://[^)\s]+)\)", r'<a href="\2">\1</a>', part)
        parts.append(part)
    return "".join(parts)


def table_markup(lines: list[str]) -> str:
    """A Markdown table as aligned monospace text."""
    rows = [[re.sub(r"\*\*|`", "", cell).strip() for cell in line.strip().strip("|").split("|")] for line in lines]
    rows = [row for row in rows if not all(re.fullmatch(r":?-{2,}:?", cell) for cell in row)]
    if not rows:
        return ""
    widths = [max(len(row[column]) if column < len(row) else 0 for row in rows)
              for column in range(max(len(row) for row in rows))]
    text = ["  ".join(cell.ljust(widths[column]) for column, cell in enumerate(row)).rstrip() for row in rows]
    return f"<tt><b>{GLib.markup_escape_text(text[0])}</b>\n{GLib.markup_escape_text(chr(10).join(text[1:]))}</tt>"


def set_markdown(widget: Gtk.Label, text: str) -> None:
    """Show `text` (Markdown) in `widget`; plain text if the markup is invalid."""
    markup = markdown_markup(text)
    try:
        Pango.parse_markup(checkable_markup(markup), -1, "\0")
        widget.set_markup(markup)
    except GLib.Error:
        widget.set_text(text.strip())


def clip_answer(text: str, limit: int | None = None) -> str | None:
    """The start of a long answer (cut at a line end when one is near), or
    None when it is short enough to show whole (REPLAY_MESSAGE_CHARS)."""
    limit = limit or REPLAY_MESSAGE_CHARS
    text = text.strip()
    if len(text) <= limit:
        return None
    cut = text.rfind("\n", 0, limit)
    return text[:cut if cut >= limit // 2 else limit].rstrip()


def replay_items(messages: list[dict]) -> list[tuple]:
    """What ChatPanel.replay() shows for Agent.messages: ("user", text, paths,
    selected) (selected: the Explorer selection sent with it),
    ("assistant", text) and ("note", text, icon, css), oldest first."""
    items: list[tuple] = []
    for message in messages:
        role, content = message.get("role"), message.get("content")
        if role == "user" and isinstance(content, list):
            content = message_text(content)
        if role == "user" and isinstance(content, str):
            if content.startswith(IMAGES_NOTE):
                continue  # view_page's images: the tool call has its note
            if content == STOPPED_NOTE:
                items.append(("note", "Stopped after many tool calls.", "dialog-error-symbolic", "request-error"))
                continue
            if content.startswith(REPORT_HEADER):
                reports, _, content = content[len(REPORT_HEADER):].partition(USER_TEXT)
                for item in reports.split(REPORT_SEPARATOR):
                    items.append(("note", item.split("\n", 1)[0], "preferences-system-time-symbolic", "dim"))
                if not content:
                    continue
            text, _, listed = content.partition(ATTACHMENT_NOTE)
            # "- /path (text file, 1.2 kB)" lines; the paths contain no " (".
            paths = [line[2:].split(" (", 1)[0].rstrip("/\\") for line in listed.splitlines()
                     if line.startswith("- ")]
            text, _, selection = text.partition(workspace.SELECTION_NOTE)
            selected = [line[2:] for line in selection.splitlines() if line.startswith("- ")]
            items.append(("user", text, paths, selected))
        elif role == "assistant":
            if isinstance(content, str) and content.strip():
                items.append(("assistant", content))
            for call in message.get("tool_calls") or []:
                function = call.get("function") or {}
                try:
                    arguments = json.loads(function.get("arguments") or "{}")
                except ValueError:
                    arguments = {}
                if not isinstance(arguments, dict):
                    arguments = {}
                if function.get("name") in ("execute_python", "execute_jupyter", "start_jupyter_job"):
                    items.append(("note", arguments.get("purpose") or "Code", "system-run-symbolic", "dim"))
                else:
                    items.append(("note", tool_summary(str(function.get("name")), arguments),
                                  "document-open-symbolic", "dim"))
    return items


def replay_chunk(items: list[tuple]) -> int:
    """How many items from the end of `items` the next replay step shows:
    about REPLAY_CHARS of text, at most REPLAY_ITEMS, at least one."""
    size = count = 0
    for item in reversed(items):
        cost = 100 if item[0] == "note" else min(len(item[1]), REPLAY_MESSAGE_CHARS)
        if count and (size + cost > REPLAY_CHARS or count >= REPLAY_ITEMS):
            break
        size += cost
        count += 1
    return count


def markdown_markup(text: str) -> str:
    """The Markdown models write (code blocks, tables, headings, lists, inline
    code, bold, links) as Pango markup. Unclosed blocks (while the answer
    streams in) are closed."""
    out: list[str] = []
    code: list[str] | None = None
    table: list[str] = []
    for line in text.split("\n"):
        if line.strip().startswith("```"):
            if table:
                out.append(table_markup(table))
                table = []
            if code is None:
                code = []
            else:
                out.append(f"<tt>{GLib.markup_escape_text(chr(10).join(code))}</tt>")
                code = None
            continue
        if code is not None:
            code.append(line)
            continue
        if line.lstrip().startswith("|"):
            table.append(line)
            continue
        if table:
            out.append(table_markup(table))
            table = []
        heading = re.match(r"#{1,6}\s+(.*)", line)
        item = re.match(r"(\s*)[-*+]\s+(.*)", line)
        if heading:
            out.append(f"<b>{inline_markup(heading.group(1))}</b>")
        elif item:
            out.append(f"{item.group(1)}• {inline_markup(item.group(2))}")
        else:
            out.append(inline_markup(line))
    if code is not None:
        out.append(f"<tt>{GLib.markup_escape_text(chr(10).join(code))}</tt>")
    if table:
        out.append(table_markup(table))
    return "\n".join(out).strip()


class Attachments(Gtk.FlowBox):
    """Files and folders attached to the next message, shown as removable
    chips; filled by the paperclip button (`button()`) or drag and drop
    (`accept_drops()`)."""

    def __init__(self, on_change=None) -> None:
        super().__init__()
        self.paths: list[str] = []
        self.on_change = on_change  # called after the chips changed (e.g. to refocus)
        self.set_selection_mode(Gtk.SelectionMode.NONE)
        self.set_max_children_per_line(20)
        self.set_no_show_all(True)

    def button(self) -> Gtk.MenuButton:
        attach = Gtk.MenuButton()
        attach.set_image(Gtk.Image.new_from_icon_name("mail-attachment-symbolic", Gtk.IconSize.BUTTON))
        attach.set_tooltip_text("Attach a file or a folder (or drop it here)")
        attach.set_valign(Gtk.Align.END)
        menu_popover(attach, [(text, lambda folder=folder: self._choose(folder), None)
                              for text, folder in (("File…", False), ("Folder…", True))])
        return attach

    def accept_drops(self, widget: Gtk.Widget) -> None:
        """Attach what is dropped onto `widget`."""
        widget.drag_dest_set(Gtk.DestDefaults.ALL, [], Gdk.DragAction.COPY)
        widget.drag_dest_add_uri_targets()
        widget.connect("drag-data-received", self._on_drop)

    def take(self) -> list[str]:
        """The attached paths; the chips are emptied."""
        paths, self.paths = self.paths, []
        self._update()
        return paths

    def _choose(self, folder: bool) -> None:
        dialog = Gtk.FileChooserNative.new(
            "Attach a folder" if folder else "Attach files",
            self.get_toplevel(),
            Gtk.FileChooserAction.SELECT_FOLDER if folder else Gtk.FileChooserAction.OPEN,
            "Attach",
            "Cancel",
        )
        dialog.set_select_multiple(not folder)
        if dialog.run() == Gtk.ResponseType.ACCEPT:
            self.attach([path for path in (file.get_path() for file in dialog.get_files()) if path])
        dialog.destroy()
        if self.on_change:
            self.on_change()

    def _on_drop(self, _widget, context, _x, _y, data, _info, time_) -> None:
        paths = [Gio.File.new_for_uri(uri).get_path() for uri in data.get_uris() or []]
        self.attach([path for path in paths if path])
        Gtk.drag_finish(context, True, False, time_)
        if self.on_change:
            self.on_change()

    def attach(self, paths: list[str]) -> None:
        for path in paths:
            if path not in self.paths and os.path.exists(path):
                self.paths.append(path)
        self._update()

    def _update(self) -> None:
        for child in self.get_children():
            self.remove(child)
        for path in self.paths:
            chip = Gtk.Box(spacing=4)
            chip.get_style_context().add_class("attachment-chip")
            folder = os.path.isdir(path)
            chip.pack_start(Gtk.Image.new_from_icon_name(
                "folder-symbolic" if folder else "text-x-generic-symbolic", Gtk.IconSize.MENU), False, False, 0)
            name = label(os.path.basename(path.rstrip("/\\")) + ("/" if folder else ""), wrap=False)
            name.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
            name.set_max_width_chars(30)
            chip.pack_start(name, False, False, 0)
            chip.pack_start(icon_button("window-close-symbolic", "Remove",
                                        lambda path=path: self._detach(path)), False, False, 0)
            chip.set_tooltip_text(path)
            chip.show_all()
            self.add(chip)
        self.set_visible(bool(self.paths))

    def _detach(self, path: str) -> None:
        self.paths.remove(path)
        self._update()
        if self.on_change:
            self.on_change()


class ChatPanel(Gtk.Box):
    """The conversation with the agent: messages, a status line, the input
    with attached files and folders (button or drag and drop)."""

    def __init__(self, on_send, on_stop) -> None:
        super().__init__(orientation=Gtk.Orientation.VERTICAL, spacing=0)
        self.on_send = on_send  # on_send(text, attachments)
        self.answer: Gtk.Label | None = None  # the assistant message being streamed
        self.answer_text = ""
        self.render_pending = False
        self.actions: list[Gtk.Button] = []  # add_note(actions=...), until the next message
        # replay(): the saved messages not shown yet, and the button that shows more.
        self.earlier: list[tuple] = []
        self.earlier_button: Gtk.Button | None = None

        scroller = Gtk.ScrolledWindow()
        scroller.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        self.list = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=10, border_width=14)
        scroller.add(self.list)
        self.follower = BottomFollower(scroller)
        self.pack_start(scroller, True, True, 0)

        status_row = Gtk.Box(spacing=8, border_width=6)
        status_row.set_margin_start(8)
        self.spinner = Gtk.Spinner()
        status_row.pack_start(self.spinner, False, False, 0)
        self.status = label("", "dim", wrap=False)
        self.status.set_ellipsize(Pango.EllipsizeMode.END)
        status_row.pack_start(self.status, True, True, 0)
        self.pack_start(status_row, False, False, 0)

        # The Explorer's selection (set_selection()): sent with each message
        # while shown; its close button leaves it out until the selection changes.
        self.selection: list[dict] = []
        self.selection_left_out = False
        self.selection_chip = Gtk.Box(spacing=4)
        self.selection_chip.get_style_context().add_class("attachment-chip")
        self.selection_chip.set_halign(Gtk.Align.START)
        self.selection_chip.set_margin_start(10)
        self.selection_chip.set_margin_end(10)
        self.selection_chip.set_margin_bottom(4)
        self.selection_chip.set_no_show_all(True)
        self.pack_start(self.selection_chip, False, False, 0)

        self.chips = Attachments(self.focus_input)
        self.chips.set_margin_start(10)
        self.chips.set_margin_end(10)
        self.pack_start(self.chips, False, False, 0)

        input_row = Gtk.Box(spacing=8, border_width=10)
        input_row.set_margin_top(0)
        input_row.pack_start(self.chips.button(), False, False, 0)
        self.input = Gtk.TextView()
        self.input.set_wrap_mode(Gtk.WrapMode.WORD_CHAR)
        self.input.set_left_margin(8)
        self.input.set_right_margin(8)
        self.input.set_top_margin(6)
        self.input.set_bottom_margin(6)
        self.input.get_style_context().add_class("chat-input")
        self.input.connect("key-press-event", self._on_input_key)
        input_scroller = Gtk.ScrolledWindow()
        input_scroller.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        input_scroller.set_shadow_type(Gtk.ShadowType.IN)
        input_scroller.set_min_content_height(56)
        input_scroller.set_max_content_height(180)
        input_scroller.set_propagate_natural_height(True)
        input_scroller.add(self.input)
        input_row.pack_start(input_scroller, True, True, 0)
        self.send_button = Gtk.Button(label="Send")
        self.send_button.get_style_context().add_class("suggested-action")
        self.send_button.set_tooltip_text("Send (Enter; Shift+Enter for a new line)")
        self.send_button.set_valign(Gtk.Align.END)
        self.send_button.connect("clicked", lambda *_: self._send())
        input_row.pack_start(self.send_button, False, False, 0)
        self.stop_button = Gtk.Button(label="Stop")
        self.stop_button.get_style_context().add_class("destructive-action")
        self.stop_button.set_tooltip_text("Stop the assistant (Esc)")
        self.stop_button.set_valign(Gtk.Align.END)
        self.stop_button.set_no_show_all(True)
        self.stop_button.connect("clicked", lambda *_: on_stop())
        input_row.pack_start(self.stop_button, False, False, 0)
        self.pack_start(input_row, False, False, 0)
        self.busy = False

        self.chips.accept_drops(self)
        # The text view has its own drop handling (it inserts the URIs as text).
        self.input.drag_dest_unset()

    def focus_input(self) -> None:
        self.input.grab_focus()

    def set_selection(self, items: list[dict]) -> None:
        """The Explorer's selection changed: [{text, label, icon}] (ExplorerPanel.describe())."""
        self.selection = list(items)
        self.selection_left_out = False
        self._update_selection_chip()

    def selected_texts(self) -> list[str]:
        """What goes with the next message (mention texts); [] when left out."""
        return [] if self.selection_left_out else [item["text"] for item in self.selection]

    def _leave_out_selection(self) -> None:
        self.selection_left_out = True
        self._update_selection_chip()
        self.focus_input()

    def _update_selection_chip(self) -> None:
        chip = self.selection_chip
        for child in chip.get_children():
            chip.remove(child)
        if not self.selected_texts():
            chip.hide()
            return
        first = self.selection[0]
        icon = first["icon"] if len(self.selection) == 1 else "edit-select-all-symbolic"
        chip.pack_start(Gtk.Image.new_from_icon_name(icon or "folder-symbolic", Gtk.IconSize.MENU), False, False, 0)
        text = first["label"] if len(self.selection) == 1 else f"{len(self.selection)} selected in the Explorer"
        name = label(text, wrap=False)
        name.set_ellipsize(Pango.EllipsizeMode.MIDDLE)
        name.set_max_width_chars(48)
        chip.pack_start(name, False, False, 0)
        chip.pack_start(icon_button("window-close-symbolic", "Leave it out of the next messages",
                                    self._leave_out_selection), False, False, 0)
        chip.set_tooltip_text("Goes with your messages: the assistant works on it unless you say otherwise.\n\n"
                              + "\n".join(item["text"] for item in self.selection))
        for child in chip.get_children():  # show_all() skips a no_show_all widget itself
            child.show_all()
        chip.show()

    def insert_mention(self, text: str) -> None:
        """The Explorer's "Mention in message": `text` at the cursor, set off
        from the words around it by spaces."""
        buffer = self.input.get_buffer()
        cursor = buffer.get_iter_at_mark(buffer.get_insert())
        before = cursor.copy()
        if before.backward_char() and not before.get_char().isspace():
            text = " " + text
        if not cursor.is_end() and not cursor.get_char().isspace():
            text += " "
        buffer.insert_at_cursor(text + (" " if cursor.is_end() else ""))
        self.focus_input()

    def _on_input_key(self, _widget, event) -> bool:
        if event.keyval in (Gdk.KEY_Return, Gdk.KEY_KP_Enter) and not event.state & Gdk.ModifierType.SHIFT_MASK:
            self._send()
            return True
        return False

    def _send(self) -> None:
        buffer = self.input.get_buffer()
        text = buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False).strip()
        if not (text or self.chips.paths) or self.busy:
            return
        buffer.set_text("")
        attachments = self.chips.take()
        self.on_send(text or "Have a look at the attachments.", attachments)

    def _add(self, widget: Gtk.Widget) -> None:
        self.list.pack_start(widget, False, False, 0)
        widget.show_all()

    @staticmethod
    def user_widgets(text: str, attachments: list[str] | tuple[str, ...] = (),
                     selected: list[str] | tuple[str, ...] = ()) -> list[Gtk.Widget]:
        bubble = label(text, "chat-user", selectable=True)
        bubble.set_halign(Gtk.Align.END)
        bubble.set_margin_start(60)
        widgets: list[Gtk.Widget] = [bubble]
        if selected:
            note = label("Selected: " + "; ".join(selected), "dim", selectable=True)
            note.set_halign(Gtk.Align.END)
            note.set_margin_start(60)
            note.set_xalign(1)
            widgets.append(note)
        if attachments:
            names = ", ".join(os.path.basename(path.rstrip("/\\")) + ("/" if os.path.isdir(path) else "")
                              for path in attachments)
            note = label(f"Attached: {names}", "dim", selectable=True)
            note.set_halign(Gtk.Align.END)
            note.set_tooltip_text("\n".join(attachments))
            widgets.append(note)
        return widgets

    @staticmethod
    def answer_label() -> Gtk.Label:
        widget = label("", "chat-assistant", selectable=True)
        widget.connect("activate-link", lambda _label, uri: open_url(uri) or True)
        return widget

    @staticmethod
    def note_widget(text: str, icon: str = "document-open-symbolic", css: str = "dim") -> Gtk.Box:
        row = Gtk.Box(spacing=6)
        row.pack_start(Gtk.Image.new_from_icon_name(icon, Gtk.IconSize.MENU), False, False, 0)
        row.pack_start(label(text, css, selectable=True), True, True, 0)
        return row

    def add_user(self, text: str, attachments: list[str] | tuple[str, ...] = (),
                 selected: list[str] | tuple[str, ...] = ()) -> None:
        self.answer = None
        self.clear_actions()
        self.follower.active = True
        for widget in self.user_widgets(text, attachments, selected):
            self._add(widget)

    def add_rating(self, callback, value: int = 0) -> None:
        """Good/Bad buttons below the current answer; `callback(1 | -1 | 0)`
        (0 = taken back). Nothing when there is no answer widget."""
        if self.answer is None:
            return
        self._render()
        row = Gtk.Box(spacing=4)
        buttons = {}
        busy = False

        def clicked(button: Gtk.ToggleButton, mine: int) -> None:
            nonlocal busy
            if busy:
                return
            busy = True
            for other, widget in buttons.items():
                widget.set_active(other == mine and button.get_active())
            busy = False
            callback(mine if button.get_active() else 0)

        for mine, icon, tip in ((1, "face-smile-symbolic", "Good answer"), (-1, "face-sad-symbolic", "Bad answer")):
            button = Gtk.ToggleButton(relief=Gtk.ReliefStyle.NONE, tooltip_text=tip)
            button.set_image(Gtk.Image.new_from_icon_name(icon, Gtk.IconSize.MENU))
            button.set_active(value == mine)
            button.connect("toggled", clicked, mine)
            buttons[mine] = button
            row.pack_start(button, False, False, 0)
        row.set_halign(Gtk.Align.START)
        self._add(row)

    def append_text(self, delta: str) -> None:
        if self.answer is None:
            self.answer = self.answer_label()
            self.answer_text = ""
            self._add(self.answer)
        self.answer_text += delta
        if not self.render_pending:
            self.render_pending = True
            GLib.timeout_add(60, self._render)

    def _render(self) -> bool:
        self.render_pending = False
        if self.answer is None:
            return False
        set_markdown(self.answer, self.answer_text)
        return False

    def replay(self, messages: list[dict]) -> None:
        """Show the end of a saved conversation (Agent.messages); the rest
        waits behind "Show earlier messages" (REPLAY_CHARS)."""
        self.answer = None
        self.earlier = replay_items(messages)
        self._show_earlier()
        self.add_note("Continued from the history. Earlier results are not shown in the Results panel.",
                      "document-open-recent-symbolic")

    def _show_earlier(self) -> None:
        """The next chunk of self.earlier, above what is shown (below the button)."""
        count = replay_chunk(self.earlier)
        chunk, self.earlier = self.earlier[len(self.earlier) - count:], self.earlier[:len(self.earlier) - count]
        position = 1 if self.earlier_button is not None else 0
        for item in chunk:
            for widget in self._replay_widgets(item):
                self.list.pack_start(widget, False, False, 0)
                self.list.reorder_child(widget, position)
                widget.show_all()
                position += 1
        if self.earlier and self.earlier_button is None:
            self.earlier_button = Gtk.Button()
            self.earlier_button.set_halign(Gtk.Align.CENTER)
            self.earlier_button.connect("clicked", lambda *_: self._show_earlier())
            self.list.pack_start(self.earlier_button, False, False, 0)
            self.list.reorder_child(self.earlier_button, 0)
            self.earlier_button.show()
        if self.earlier_button is not None:
            if self.earlier:
                self.earlier_button.set_label(f"Show earlier messages ({len(self.earlier)} more)")
            else:
                self.earlier_button.destroy()
                self.earlier_button = None

    def _replay_widgets(self, item: tuple) -> list[Gtk.Widget]:
        kind = item[0]
        if kind == "user":
            return self.user_widgets(item[1], item[2], item[3] if len(item) > 3 else ())
        if kind == "note":
            return [self.note_widget(item[1], item[2], item[3])]
        text = item[1]
        widget = self.answer_label()
        start = clip_answer(text)
        if start is None:
            set_markdown(widget, text)
            return [widget]
        set_markdown(widget, start + "\n\n…")
        button = Gtk.Button(label="Show the whole answer")
        button.set_halign(Gtk.Align.START)

        def show_all(_button) -> None:
            set_markdown(widget, text)
            button.destroy()

        button.connect("clicked", show_all)
        return [widget, button]

    def add_note(self, text: str, icon: str = "document-open-symbolic", css: str = "dim",
                 actions: tuple[tuple[str, object], ...] = ()) -> None:
        """`actions`: (label, callback) buttons below the note; they work until
        the next message or the next note with actions (clear_actions())."""
        if self.answer is not None:
            self._render()
        self.answer = None
        if actions:
            self.clear_actions()
        row = Gtk.Box(spacing=6)
        row.pack_start(Gtk.Image.new_from_icon_name(icon, Gtk.IconSize.MENU), False, False, 0)
        if actions:
            column = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6)
            column.pack_start(label(text, css, selectable=True), False, False, 0)
            buttons = Gtk.Box(spacing=6)
            for text_, callback in actions:
                button = Gtk.Button(label=text_)
                button.connect("clicked", lambda _button, callback=callback: callback())
                buttons.pack_start(button, False, False, 0)
                self.actions.append(button)
            column.pack_start(buttons, False, False, 0)
            row.pack_start(column, True, True, 0)
            self._add(row)
        else:
            self._add(self.note_widget(text, icon, css))

    def add_image(self, summary: str, data: bytes, path: str) -> None:
        """A note with a thumbnail of what view_page showed the model."""
        self.add_note(summary, "image-x-generic-symbolic")
        thumbnail = thumbnail_widget(data, path)
        if thumbnail is not None:
            thumbnail.set_margin_start(22)  # under the note's text, past its icon
            self._add(thumbnail)

    def clear_actions(self) -> None:
        """Disable the buttons of the last note: they belong to that moment."""
        for button in self.actions:
            button.set_sensitive(False)
        self.actions = []

    def set_busy(self, busy: bool, status: str = "") -> None:
        self.busy = busy
        self.spinner.start() if busy else self.spinner.stop()
        self.status.set_text(status)
        self.send_button.set_visible(not busy)
        self.stop_button.set_visible(busy)


# --- the window ----------------------------------------------------------------
class AssistantWindow(Gtk.Window):
    """Starts as a centered prompt; grows to the work area with the docking
    layout (dock.py): by default the Explorer left, Details in the middle,
    the Results right and the conversation along the bottom."""

    def __init__(self, app: ChemAssistentApp) -> None:
        super().__init__(type=Gtk.WindowType.TOPLEVEL, title="ChemAssistent")
        self.app = app
        self.dock: Dock | None = None
        self.explorer: ExplorerPanel | None = None
        self.details: DetailsPanel | None = None
        self.dock_size: tuple[int, int] | None = None  # the dock's size the panes were last set for
        self.layout_timer = 0  # the pending debounced layout save (GLib source id)
        self.chat: ChatPanel | None = None
        self.results: ResultsPanel | None = None
        self.agent: Agent | None = None
        self.conversation_id: str | None = None
        self.conversation_title = ""
        self.saved_messages = 0  # how many messages history has; saves only on change
        # Teaching data (training.py): recorded only for the built-in agent and while the setting is on.
        self.recording = False
        self.training_events: dict[str, dict] = {}
        self.training_ratings: dict[int, int] = {}
        self.training_turns: list[dict] = []
        self.training_models: list[str] = []
        self.training_dirty = False  # something besides the messages changed since the last record
        self.expanded = False
        self.closed = False
        self.loading = False  # a saved conversation waits for _grow() to be shown
        self.auto_run = "off"  # the conversation's auto-run mode; set in _start_conversation
        self.run_mode_button: Gtk.MenuButton | None = None
        self.model_button: Gtk.MenuButton | None = None
        self.model_label: Gtk.Label | None = None
        self.model_list: ModelList | None = None
        self.model_status: Gtk.Label | None = None
        self.model_reload: Gtk.Button | None = None
        # JupyterLab (config.jupyter_url): the conversation's notebook/kernel and exchange folder.
        self.jupyter: JupyterBridge | None = None
        self.exchange: Path | None = None
        self.jobs_button: Gtk.MenuButton | None = None
        self.jobs_label: Gtk.Label | None = None
        # The conversation's MCP servers (mcp_client.py), for both kinds of agent.
        self.mcp: McpHub | None = None

        self.set_decorated(False)
        self.set_resizable(False)
        self.set_keep_above(True)
        self.set_skip_taskbar_hint(True)
        self.set_skip_pager_hint(True)
        self.set_type_hint(Gdk.WindowTypeHint.DIALOG)
        try:
            self.set_icon_from_file(str(ICON_FILE))
        except GLib.Error:
            pass
        screen = self.get_screen()
        visual = screen.get_rgba_visual()
        if visual is not None and screen.is_composited():
            self.set_visual(visual)
        self.get_style_context().add_class("popup-window")

        self.stack = Gtk.Stack()
        self.stack.set_hhomogeneous(False)
        self.stack.set_vhomogeneous(False)
        self.stack.add_named(self._build_prompt(), "prompt")
        self.add(self.stack)

        self.connect("key-press-event", self._on_key)
        self.connect("delete-event", lambda *_: self.close_conversation() or True)
        self.connect("notify::is-active", lambda *_: self.results and self.results._update_counter())

    # --- prompt -------------------------------------------------------------
    def _build_prompt(self) -> Gtk.Widget:
        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=8)
        box.get_style_context().add_class("prompt-box")
        box.set_border_width(4)

        head = Gtk.Box(spacing=10)
        try:
            from gi.repository import GdkPixbuf  # type: ignore

            pixbuf = GdkPixbuf.Pixbuf.new_from_file_at_size(str(DARK_UI_ICON_FILE), 28, 28)
            head.pack_start(Gtk.Image.new_from_pixbuf(pixbuf), False, False, 0)
        except GLib.Error:
            pass
        head.pack_start(label("Ask Chemotion", "prompt-heading", wrap=False), False, False, 0)
        head.pack_end(icon_button("emblem-system-symbolic", "Settings", open_settings), False, False, 0)
        box.pack_start(head, False, False, 0)

        self.entry = Gtk.Entry()
        self.entry.set_width_chars(56)
        self.entry.set_placeholder_text("e.g. “Which samples are in my collection Main Test?”")
        self.entry.connect("activate", lambda *_: self._submit())
        # The entry has its own drop handling (it inserts the URIs as text).
        self.entry.drag_dest_unset()
        self.prompt_attachments = Attachments(lambda: self.entry.grab_focus())
        entry_row = Gtk.Box(spacing=6)
        attach = self.prompt_attachments.button()
        attach.set_valign(Gtk.Align.CENTER)
        entry_row.pack_start(attach, False, False, 0)
        entry_row.pack_start(self.entry, True, True, 0)
        box.pack_start(entry_row, False, False, 0)
        box.pack_start(self.prompt_attachments, False, False, 0)
        self.prompt_attachments.accept_drops(box)

        self.hint = label("", "prompt-hint")
        box.pack_start(self.hint, False, False, 0)
        self.error = label("", "prompt-error")
        self.error.set_no_show_all(True)
        box.pack_start(self.error, False, False, 0)

        self.recent = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=4)
        self.recent.pack_start(label("Recent conversations", "prompt-hint", wrap=False), False, False, 0)
        self.recent_list = Gtk.ListBox()
        self.recent_list.get_style_context().add_class("recent-list")
        self.recent_list.set_selection_mode(Gtk.SelectionMode.NONE)
        self.recent_list.connect("row-activated", lambda _list, row: self.resume(row.conversation_id))
        self.recent.pack_start(self.recent_list, False, False, 0)
        box.pack_start(self.recent, False, False, 0)

        outer = Gtk.Box()
        outer.pack_start(box, True, True, 0)
        return outer

    def open_prompt(self) -> None:
        try:
            config = load_config()
            self.hint.set_text(f"Enter starts the assistant · Esc closes · {AGENT_SHORT[config.agent]}: "
                               f"{model_name(config.ai_model)}"
                               + (" · JupyterLab" if config.jupyter and config.agent not in CLI_AGENTS else ""))
            self.set_default_size(config.prompt_width, -1)
            self.entry.set_width_chars(max(30, config.prompt_width // 11))
        except ValueError:
            self.hint.set_text("Enter starts the assistant · Esc closes")
        self.show_all()
        self.error.hide()
        self._fill_recent()
        width, height = self.get_size()
        area = work_area()
        self.move(area.x + (area.width - width) // 2, area.y + (area.height - height) // 3)
        self.present_now()
        self.entry.grab_focus()

    def _fill_recent(self) -> None:
        for row in self.recent_list.get_children():
            self.recent_list.remove(row)
        entries = history.entries(RECENT_CONVERSATIONS)
        for entry in entries:
            row = Gtk.ListBoxRow()
            row.conversation_id = entry.id
            line = Gtk.Box(spacing=8)
            line.pack_start(Gtk.Image.new_from_icon_name("document-open-recent-symbolic", Gtk.IconSize.MENU),
                            False, False, 0)
            title = label(entry.title, "recent-title", wrap=False)
            title.set_ellipsize(Pango.EllipsizeMode.END)
            line.pack_start(title, True, True, 0)
            if any(job.get("wake", True) for job in self.app.jobs.undelivered(entry.id)):
                line.pack_start(label("job finished", "request-target", wrap=False), False, False, 0)
            elif any(job["state"] in ACTIVE for job in self.app.jobs.list(entry.id)):
                line.pack_start(label("job running", "dim", wrap=False), False, False, 0)
            line.pack_start(label(history.age(entry.updated), "dim", wrap=False), False, False, 0)
            line.pack_start(icon_button("user-trash-symbolic", "Delete from the history",
                                        lambda entry_id=entry.id: self._forget(entry_id)), False, False, 0)
            row.add(line)
            row.set_tooltip_text(f"Continue this conversation ({entry.model})" if entry.model
                                 else "Continue this conversation")
            self.recent_list.add(row)
        self.recent.show_all() if entries else self.recent.hide()

    def _forget(self, conversation_id: str) -> None:
        try:
            history.delete(conversation_id)
        except OSError as exc:
            self.show_error(f"Could not delete it: {exc}")
        self._fill_recent()
        self.entry.grab_focus()

    def present_now(self) -> None:
        self.show()
        self.deiconify()
        self.present_with_time(server_time(self))

    def show_error(self, text: str) -> None:
        self.error.set_text(text)
        self.error.show()
        self.entry.grab_focus()

    def _ready_config(self) -> Config | None:
        """The config, or None after showing why no conversation can start."""
        try:
            config = load_config()
        except ValueError as exc:
            self.show_error(f"{exc}\nOpen the settings with the gear button.")
            return None
        problem = ai_problem(read_raw_config()) or command_problem(config)
        if problem:
            self.show_error(f"{problem}\nOpen the settings with the gear button.")
            return None
        if not workspace.reference_ready():
            self.show_error(f"The Chemotion API reference is missing in {WORKSPACE_DIR}. Run install.sh "
                            "(or setup_workspace.sh in the source tree).")
            return None
        return config

    def _submit(self) -> None:
        text = self.entry.get_text().strip()
        if not (text or self.prompt_attachments.paths):
            self.start_empty()  # Enter on an empty prompt: the conversation view, nothing asked yet
            return
        config = self._ready_config()
        if config is not None:
            self._start_conversation(config, text or "Have a look at the attachments.",
                                     attachments=self.prompt_attachments.take())

    def start_empty(self) -> None:
        """The conversation view without a first message (a config problem stays in the prompt)."""
        config = self._ready_config()
        if config is not None:
            self._start_conversation(config, None, empty=True)

    def resume(self, conversation_id: str) -> None:
        data = history.load(conversation_id)
        if data is None:
            self.show_error("This conversation cannot be read any more.")
            self._fill_recent()
            return
        config = self._ready_config()
        if config is None:
            return
        self._start_conversation(config, None, conversation_id, data)

    # --- conversation ---------------------------------------------------------
    def _build_conversation(self, model: str) -> Gtk.Widget:
        main = Gtk.Box(orientation=Gtk.Orientation.VERTICAL)
        main.get_style_context().add_class("assistant-main")

        header = Gtk.Box(spacing=8)
        header.get_style_context().add_class("assistant-header")
        # The window has no title bar: drag it by the header.
        handle = Gtk.EventBox()
        handle.add(header)
        handle.connect("button-press-event", self._on_header_press)
        try:
            from gi.repository import GdkPixbuf  # type: ignore

            pixbuf = GdkPixbuf.Pixbuf.new_from_file_at_size(str(DARK_UI_ICON_FILE), 22, 22)
            header.pack_start(Gtk.Image.new_from_pixbuf(pixbuf), False, False, 0)
        except GLib.Error:
            pass
        header.pack_start(label("ChemAssistent", "assistant-title", wrap=False), False, False, 0)
        header.pack_start(self._build_model_button(model), False, False, 0)
        header.pack_end(icon_button("window-close-symbolic", "End the conversation and close", self.close_conversation),
                        False, False, 0)
        header.pack_end(icon_button("window-minimize-symbolic", "Minimize (the Chemotion icon brings it back)",
                                    self.iconify), False, False, 0)
        header.pack_end(icon_button("emblem-system-symbolic", "Settings", open_settings), False, False, 0)
        header.pack_end(icon_button("document-new-symbolic", "New conversation", self.app.new_conversation),
                        False, False, 0)
        header.pack_end(self._build_run_mode_button(), False, False, 0)
        self.chat = ChatPanel(self._send, self._stop)
        self.results = ResultsPanel()
        self.explorer = ExplorerPanel(open_url, open_settings, mention=self.chat.insert_mention,
                                      on_select=self._explorer_selected)
        self.details = DetailsPanel(open_url, self.chat.insert_mention,
                                   request=self.explorer.worker.request,
                                   download_targets=self.download_targets)
        saved = self.app.layout_saver.latest  # the last window's, even if not written yet
        if saved is None:
            try:  # the saved layout, without waiting for the keyring (no secrets needed)
                saved = read_raw_config(secrets=False).get("dock_layout")
            except Exception:  # noqa: BLE001 - a broken config must not stop the conversation
                LOG.exception("could not read the saved layout")
        self.dock = Dock(normalize_layout(saved, PANELS), self._layout_changed)
        widgets = {"conversation": self.chat, "results": self.results, "explorer": self.explorer,
                   "details": self.details}
        for panel_id, widget in widgets.items():
            title, icon, tip = PANEL_INFO[panel_id]
            self.dock.add_panel(panel_id, title, icon, widget, tooltip=tip)
        # The zone buttons sit left of the run-mode button (pack_end: packed first = rightmost).
        for button in reversed(self.dock.toggle_buttons()):
            button.set_relief(Gtk.ReliefStyle.NONE)
            header.pack_end(button, False, False, 0)
        self.dock.connect("size-allocate", self._dock_allocated)
        header.pack_end(self._build_jobs_button(), False, False, 0)
        main.pack_start(handle, False, False, 0)

        self._add_job_links()
        main.pack_start(self.dock, True, True, 0)
        return main

    # --- docking layout ---------------------------------------------------------
    def download_targets(self) -> dict:
        """Where the Details panel puts downloaded files: `jupyter` = (exchange folder,
        sync) with JupyterLab on (None otherwise), `downloads` = the folder of "Open"."""
        bridge = self.jupyter
        jupyter = None
        if bridge is not None and self.exchange is not None:
            def sync() -> list[str]:
                notes: list[str] = []
                with bridge.lock:
                    bridge.sync_up(notes)
                return notes
            jupyter = (self.exchange, sync)
        return {"jupyter": jupyter, "downloads": history.downloads_dir(self.conversation_id or "explorer")}

    def _explorer_selected(self, items: list[dict]) -> None:
        """The Explorer's selection: the chat's chip and the Details panel."""
        if self.chat is not None:
            self.chat.set_selection(items)
        if self.details is not None:
            self.details.show_items(items)

    def _dock_allocated(self, _dock, allocation) -> None:
        """The dock got a new size (the window grew or was resized): set the panes
        to the saved fractions of it. Done on idle (set_position inside a
        size-allocate re-runs the layout), once per size."""
        size = (allocation.width, allocation.height)
        if size == self.dock_size or allocation.width <= 1:
            return
        self.dock_size = size
        GLib.idle_add(self._apply_dock_sizes, size)

    def _apply_dock_sizes(self, size: tuple[int, int]) -> bool:
        if not self.closed and self.dock is not None and size == self.dock_size and self.expanded:
            self.dock.apply_sizes(*size)
        return False

    def _layout_changed(self, layout: dict) -> None:
        """The dock reports a change: save it 800 ms after the last one."""
        if self.closed:
            return
        if self.layout_timer:
            GLib.source_remove(self.layout_timer)
        self.layout_timer = GLib.timeout_add(SAVE_DELAY_MS, self._save_layout_now)

    def _save_layout_now(self) -> bool:
        self.layout_timer = 0
        if self.dock is not None:
            self._save_layout(self.dock.layout())
        return False

    def _save_layout(self, layout: dict) -> None:
        self.app.layout_saver.save(layout)

    # --- auto-run mode ----------------------------------------------------------
    def _build_run_mode_button(self) -> Gtk.MenuButton:
        """The header menu that switches this conversation's auto-run mode."""
        button = Gtk.MenuButton()
        button.set_relief(Gtk.ReliefStyle.NONE)
        self.run_mode_button = button
        self._update_run_mode_icon()
        return button

    def _set_auto_run(self, mode: str) -> None:
        """Switch the mode for this conversation (and the agent's tool
        descriptions); the config default for new conversations is unchanged."""
        if mode not in AUTO_RUN_MODES or mode == self.auto_run:
            return
        self.auto_run = mode
        if self.agent is not None:
            self.agent.set_auto_run(mode)
        self._update_run_mode_icon()

    def _update_run_mode_icon(self) -> None:
        """The button's icon, tooltip and menu for the current mode."""
        if self.run_mode_button is None:
            return
        mode = self.auto_run if self.auto_run in RUN_MODE_ICONS else "off"
        menu_popover(self.run_mode_button, [(AUTO_RUN_LABELS[item], lambda item=item: self._set_auto_run(item),
                                             item == mode) for item in AUTO_RUN_MODES])
        self.run_mode_button.set_image(Gtk.Image.new_from_icon_name(
            RUN_MODE_ICONS[mode], Gtk.IconSize.BUTTON))
        self.run_mode_button.set_tooltip_text(f"Code execution: {AUTO_RUN_LABELS[mode]}")
        self.run_mode_button.show_all()

    # --- background jobs ---------------------------------------------------------------
    def _build_jobs_button(self) -> Gtk.MenuButton:
        """The header menu with this conversation's background jobs (hidden without any)."""
        button = Gtk.MenuButton()
        button.set_relief(Gtk.ReliefStyle.NONE)
        button.set_tooltip_text("Background jobs in JupyterLab")
        box = Gtk.Box(spacing=4)
        box.pack_start(Gtk.Image.new_from_icon_name("preferences-system-time-symbolic", Gtk.IconSize.BUTTON),
                       False, False, 0)
        self.jobs_label = label("", "dim", wrap=False)
        box.pack_start(self.jobs_label, False, False, 0)
        button.add(box)
        box.show_all()
        button.set_no_show_all(True)  # shown with the first job
        self.jobs_button = button
        self._fill_jobs_menu()
        GLib.timeout_add_seconds(JOB_MENU_REFRESH_S, self._refresh_jobs_menu)
        return button

    def _refresh_jobs_menu(self) -> bool:
        """Keeps the run times current; not while the menu is open."""
        if self.closed:
            return False
        if self.jobs_button is not None and not self.jobs_button.get_active():
            self._fill_jobs_menu()
        return True

    def _fill_jobs_menu(self) -> None:
        if self.jobs_button is None or self.conversation_id is None:
            return
        jobs = self.app.jobs.list(self.conversation_id)
        self.jobs_button.set_visible(bool(jobs))
        running = sum(job["state"] in ACTIVE for job in jobs)
        self.jobs_label.set_text(f"{running} running" if running else f"{len(jobs)} job{'s' * (len(jobs) != 1)}")
        menu = Gtk.Menu()
        for job in reversed(jobs):
            purpose = job.get("purpose") or job["id"]
            if len(purpose) > 60:
                purpose = purpose[:59] + "…"
            since = duration((job.get("finished") or time.time()) - job["started"])
            item = Gtk.MenuItem(label=f"{purpose} · {job['state']} · {since}")
            submenu = Gtk.Menu()
            if job.get("problem"):
                problem = Gtk.MenuItem(label=f"Cannot check it: {job['problem'][:MAX_MODEL_ERROR_CHARS]}")
                problem.set_sensitive(False)
                submenu.append(problem)
            notebook = Gtk.MenuItem(label="Open its notebook in JupyterLab")
            notebook.connect("activate", lambda _item, url=job["notebook_url"]: open_url(url))
            submenu.append(notebook)
            if job["state"] == "running":
                cancel = Gtk.MenuItem(label="Cancel the job")
                cancel.connect("activate", lambda _item, job=job: self._cancel_job(job))
                submenu.append(cancel)
            item.set_submenu(submenu)
            menu.append(item)
        menu.show_all()
        self.jobs_button.set_popup(menu)

    def _add_job_links(self) -> None:
        """The notebooks of this conversation's background jobs (also those of
        earlier sessions) into the Links tab; add_link() takes each URL once."""
        if self.results is None or self.conversation_id is None:
            return
        for job in self.app.jobs.list(self.conversation_id):
            self.results.add_link("JupyterLab", f"Job notebook: {job.get('purpose') or job['id']}",
                                  job["notebook_url"])

    def _cancel_job(self, job: dict) -> None:
        self.app.jobs.cancel(job["id"])
        if self.chat is not None:
            self.chat.add_note(f"Cancelling background job {job['id']} ({job.get('purpose') or 'no purpose'}); "
                               "the assistant learns about it with your next message.",
                               "media-playback-stop-symbolic")

    def jobs_changed(self) -> None:
        self._fill_jobs_menu()
        self._add_job_links()
        self._deliver_jobs()

    def _reports(self) -> list[dict]:
        """Jobs of this conversation whose report the agent has not had yet."""
        if self.conversation_id is None:
            return []
        return [job for job in self.app.jobs.undelivered(self.conversation_id) if job.get("report")]

    def _take_reports(self, reports: list[dict]) -> str:
        """Show the reports as notes, mark them delivered; the message text."""
        for job in reports:
            self.chat.add_note(job["report"].split("\n", 1)[0], "preferences-system-time-symbolic")
        self.app.jobs.mark_delivered(reports)
        return REPORT_HEADER + REPORT_SEPARATOR.join(clip(job["report"]) for job in reports)

    def _deliver_jobs(self) -> bool:
        """Jobs ended: their reports go to the agent as a new turn, once it is idle."""
        if self.closed or self.loading or self.agent is None or self.agent.busy or self.chat is None:
            return False
        reports = self._reports()
        if not any(job.get("wake", True) for job in reports):
            return False  # only cancelled jobs: they go with the next message
        self.chat.clear_actions()
        text = self._take_reports(reports)
        self.chat.set_busy(True, "Working…")
        self.agent.busy = True
        threading.Thread(target=self.agent.send, args=(text,), daemon=True).start()
        return False

    # --- model ---------------------------------------------------------------------
    def _build_model_button(self, model: str) -> Gtk.MenuButton:
        """The header menu that switches this conversation's model."""
        button = Gtk.MenuButton()
        button.set_relief(Gtk.ReliefStyle.NONE)
        button.set_tooltip_text("Model for this conversation")
        box = Gtk.Box(spacing=4)
        self.model_label = label(self._model_text(model), "dim", wrap=False)
        box.pack_start(self.model_label, False, False, 0)
        box.pack_start(Gtk.Image.new_from_icon_name("pan-down-symbolic", Gtk.IconSize.MENU), False, False, 0)
        button.add(box)
        # Not menu_popover(): the Gemini API lists hundreds of models, so a
        # search field over a scrolled list (model_picker.py).
        popover = Gtk.Popover(relative_to=button)
        self.model_list = ModelList(lambda model: _chosen(popover, lambda: self._set_model(model)), model_name)
        self.model_status = label("", "dim")
        self.model_status.set_max_width_chars(40)
        self.model_reload = Gtk.Button(label="Load again", halign=Gtk.Align.START)
        self.model_reload.connect("clicked", lambda *_: self.agent and self.app.load_models(self.agent.config, True))
        content = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=6, border_width=6)
        content.pack_start(self.model_list, True, True, 0)
        content.pack_start(self.model_status, False, False, 0)
        content.pack_start(self.model_reload, False, False, 0)
        content.show_all()
        popover.add(content)
        popover.connect("show", lambda *_: self.model_list and self.model_list.prepare(button))
        button.set_popover(popover)
        self.model_button = button
        self.models_changed()
        return button

    def _model_text(self, model: str) -> str:
        agent = self.agent.config.agent if self.agent is not None else "api"
        return f"· {model_name(model)}" if agent == "api" else f"· {AGENT_SHORT[agent]} · {model_name(model)}"

    def models_changed(self) -> None:
        """(Re)fill the model list: the app's models, or why they are missing.
        The built-in agent learns whether its model takes images."""
        if isinstance(self.agent, Agent) and self.app.models is not None:
            self.agent.set_vision(self.app.vision(self.agent.config, self.agent.config.ai_model))
        if self.model_list is None or self.agent is None:
            return
        models, error = self.app.models, self.app.models_error
        self.model_list.set_models(models or (), self.agent.config.ai_model)
        if error:
            if len(error) > MAX_MODEL_ERROR_CHARS:
                error = error[: MAX_MODEL_ERROR_CHARS - 1] + "…"
            status = f"Could not load the models: {error}"
        else:
            status = "Loading models…" if models is None else ""
        self.model_status.set_text(status)
        self.model_status.set_visible(bool(status))
        self.model_reload.set_visible(models is None and bool(error))

    def _set_model(self, model: str) -> None:
        """Switch the model for this conversation from the next request on;
        the config default for new conversations is unchanged."""
        if self.agent is None or model == self.agent.config.ai_model:
            return
        self.agent.set_model(model)
        if model not in self.training_models:
            self.training_models.append(model)
        if self.model_label is not None:
            self.model_label.set_text(self._model_text(model))
        if self.chat is not None:
            self.chat.add_note(f"Model: {model_name(model)}", "emblem-synchronizing-symbolic")
        self.models_changed()

    def _choose_model(self) -> None:
        if self.model_button is not None:
            self.model_button.set_active(True)

    def _start_conversation(self, config: Config, text: str | None, conversation_id: str | None = None,
                            saved: dict | None = None, attachments: list[str] | None = None,
                            empty: bool = False) -> None:
        """A new conversation starting with `text` (and `attachments`), an `empty` one that
        waits for the first message, or a `saved` one from the history."""
        self.conversation_id = conversation_id = conversation_id or history.new_id()
        on_event = lambda kind, data: GLib.idle_add(self._on_agent_event, kind, data)  # noqa: E731
        # Started by the agent before its first request (a CLI agent's bridge asks for the tools).
        self.mcp = McpHub(config.mcp_servers)
        if config.agent in CLI_AGENTS:
            # A CLI agent reaches only execute_python (mcp_bridge.py), not JupyterLab.
            listener = self.app.server.listener
            self.agent = CliAgent(config, workspace.system_prompt(developer=config.developer_mode,
                                                                  history=config.history_access),
                                  on_event, auto_run=config.auto_run, endpoint=(listener.address, listener.token))
        else:
            if config.jupyter:
                self.exchange = history.exchange_dir(self.conversation_id)
                self.jupyter = JupyterBridge(config, self.conversation_id, self.exchange)
            self.agent = Agent(
                config,
                workspace.system_prompt(self.exchange, config.developer_mode, config.history_access),
                self._execute,
                on_event,
                auto_run=config.auto_run,
                exchange=self.exchange,
                jobs=lambda: self.app.jobs.info(conversation_id),
                mcp=self.mcp,
                vision=self.app.vision(config, config.ai_model),
            )
        self.conversation_title = str(saved.get("title") or "") if saved else (text or "")
        self.auto_run = config.auto_run  # the header menu can change it for this conversation
        self.recording = training.recording_enabled(config)
        self.training_models = [config.ai_model]
        if self.recording and saved:
            record = training.load(self.conversation_id)
            if record:
                self.training_events = dict(record.get("events") or {})
                self.training_ratings = {int(i): int(v) for i, v in (record.get("ratings") or {}).items()}
                self.training_turns = list(record.get("turns") or [])
                self.training_models = list((record.get("meta") or {}).get("models") or []) or self.training_models
                if config.ai_model not in self.training_models:
                    self.training_models.append(config.ai_model)
        self.stack.add_named(self._build_conversation(config.ai_model), "conversation")
        self.app.load_models(config)
        self._check_chemotion_version(config, conversation_id)
        self.stack.show_all()
        self.stack.set_visible_child_name("conversation")
        self.expanded = True
        self.set_keep_above(False)
        self.set_skip_taskbar_hint(False)
        self.set_skip_pager_hint(False)
        self.set_title(f"ChemAssistent – {self.conversation_title[:60]}" if self.conversation_title
                       else "ChemAssistent")
        if saved:
            roots = [str(root) for root in saved.get("roots") or []]
            if isinstance(self.agent, CliAgent):
                # The CLI's session only continues in the same CLI; otherwise it gets a transcript.
                session = str(saved.get("session") or "") if saved.get("agent") == config.agent else ""
                self.agent.restore(saved["messages"], roots, session)
            else:
                self.agent.restore(saved["messages"], roots)
            self.saved_messages = len(self.agent.messages) - 1
            if self.jupyter is not None and any(
                    call.get("function", {}).get("name") == "execute_jupyter"
                    for message in self.agent.messages for call in message.get("tool_calls") or []):
                self.results.add_link("JupyterLab", "Notebook of this conversation", self.jupyter.notebook_url)
        # Set but unusable: say so, or the agent quietly works without it.
        problem = jupyter_problem(read_raw_config())
        if text is not None or empty:
            self._jupyter_note(problem)
            if empty:
                self._grow(self.chat.focus_input)  # once grown: the layout may move the focus meanwhile
            else:
                self._grow()
                self._send(text, attachments or ())
            return
        # The history is laid out once, at the final width (a long chat took seconds per width).
        self.loading = True
        self.chat.set_busy(True, "Loading the conversation…")
        self._grow(lambda: self._show_saved(problem))

    def _check_chemotion_version(self, config: Config, conversation_id: str) -> None:
        """Warn when the installed chemotionapi does not fit the server's ELN version (in a thread;
        nothing is shown when the server or the release list cannot be reached)."""
        def show(text: str, tries: int = 0) -> bool:
            if self.closed or self.chat is None or self.conversation_id != conversation_id:
                return False
            if self.agent is not None and self.agent.busy and tries < VERSION_NOTE_TRIES:
                # A note would cut a streamed answer in two: wait for the turn to end.
                GLib.timeout_add(VERSION_NOTE_RETRY_MS, show, text, tries + 1)
                return False
            self.chat.add_note(text, "dialog-warning-symbolic", "request-error",
                               actions=(("Open settings", open_settings),))
            return False

        self.app.check_chemotion_version(config, lambda text: GLib.idle_add(show, text))

    def _jupyter_note(self, problem: str | None) -> None:
        if problem:
            self.chat.add_note(f"JupyterLab is off for this conversation: {problem}", "dialog-warning-symbolic",
                               "request-error")

    def _show_saved(self, problem: str | None) -> None:
        """A continued conversation, once the window has grown."""
        self.loading = False
        if self.closed or self.chat is None or self.agent is None:
            return
        self.chat.set_busy(False)
        self.chat.replay(self.agent.messages[1:])
        self._jupyter_note(problem)
        self.chat.focus_input()
        GLib.idle_add(self._deliver_jobs)  # jobs that ended while it was closed

    def _save_history(self) -> None:
        """Store the conversation (after every answer and on close)."""
        if self.agent is None or self.conversation_id is None:
            return
        # Without the system prompt, view_page's images as text notes (no base64 on disk).
        messages = without_images(self.agent.messages[1:])
        if not any(message.get("role") == "user" for message in messages):
            return
        if self.recording and (len(messages) != self.saved_messages or self.training_dirty):
            self._save_training()
        if len(messages) == self.saved_messages:
            return
        roots = [str(path) for path in self.agent.attachments]  # not the agent's own roots
        try:
            history.save(self.conversation_id, self.conversation_title, model_name(self.agent.config.ai_model),
                         messages, roots, self.agent.config.agent, getattr(self.agent, "session", ""))
        except OSError as exc:
            LOG.warning("Could not save the conversation: %s", exc)
        else:
            self.saved_messages = len(messages)

    def _save_training(self) -> None:
        """Write the teaching-data record of this conversation (a small local
        file, like the history); failures are only logged."""
        agent = self.agent
        if not self.recording or not isinstance(agent, Agent) or self.conversation_id is None:
            return
        try:
            messages = without_images(agent.messages)
            system_prompt = str(messages[0].get("content") or "") if messages else ""
            meta = training.conversation_meta(
                config=agent.config, model=agent.config.ai_model, models=list(self.training_models),
                auto_run=self.auto_run, jupyter=self.jupyter is not None, system_prompt=system_prompt)
            training.record(self.conversation_id, messages=messages, tools=agent.current_tools(),
                            events=self.training_events, ratings=self.training_ratings,
                            turns=self.training_turns, meta=meta)
        except Exception as exc:  # noqa: BLE001 - recording must never disturb the conversation
            LOG.warning("Could not record the training data: %s", exc)
        else:
            self.training_dirty = False

    def _offer_rating(self) -> None:
        """Under the answer that ended a turn: Good/Bad buttons (teaching data)."""
        if not self.recording or self.agent is None:
            return
        for index in range(len(self.agent.messages) - 1, 0, -1):
            message = self.agent.messages[index]
            if message.get("role") == "assistant":
                if not str(message.get("content") or "").strip():
                    return
                break
        else:
            return

        def rate(value: int) -> None:
            if value:
                self.training_ratings[index] = value
            else:
                self.training_ratings.pop(index, None)
            self.training_dirty = True
            self._save_training()

        self.chat.add_rating(rate, self.training_ratings.get(index, 0))

    def _send(self, text: str, attachments: list[str] | tuple[str, ...] = ()) -> None:
        if self.agent is None or self.agent.busy:
            return
        # Reports the agent has not had yet (e.g. cancelled jobs) go first.
        reports = self._reports()
        if not self.conversation_title:  # first message of an empty conversation
            self.conversation_title = text or ", ".join(Path(path).name for path in attachments)
            self.set_title(f"ChemAssistent – {self.conversation_title[:60]}")
        # The Explorer's selection: what the message is about unless it says otherwise.
        selected = self.chat.selected_texts()
        typed = text + workspace.selection_note(selected)
        message = self._take_reports(reports) + USER_TEXT + typed if reports else typed
        self.chat.add_user(text, attachments, selected)
        self.chat.set_busy(True, "Working…")
        self.agent.busy = True  # before the thread starts: no second send meanwhile
        # "/mcp ...": this turn may list, add and remove MCP servers.
        threading.Thread(target=self.agent.send, args=(message, attachments, mcp_command(text)),
                         daemon=True).start()

    def _retry(self) -> None:
        """Repeat the failed request (maybe with another model)."""
        if self.agent is None or self.agent.busy:
            return
        self.chat.clear_actions()
        self.chat.set_busy(True, "Working…")
        self.agent.busy = True
        threading.Thread(target=self.agent.retry, daemon=True).start()

    def _stop(self) -> None:
        if self.agent is not None and self.agent.busy:
            self.chat.set_busy(True, "Stopping…")
            self.agent.cancel()

    def _on_agent_event(self, kind: str, data) -> bool:
        if self.closed or self.chat is None:
            return False
        if kind == "text":
            self.chat.append_text(data)
            self.chat.set_busy(True, "Writing…")
        elif kind == "thinking":
            self.chat.set_busy(True, "Thinking…")
        elif kind == "status":
            self.chat.set_busy(True, data)
        elif kind == "warning":
            self.chat.add_note(data, "dialog-warning-symbolic", "request-error")
        elif kind == "tool":
            self.chat.add_note(data)
            self.chat.set_busy(True, "Working…")
        elif kind == "image":
            self.chat.add_image(data["summary"], data["data"], data["path"])
            self.chat.set_busy(True, "Looking…")
        elif kind == "error":
            self.chat.add_note(data, "dialog-error-symbolic", "request-error",
                               (("Retry", self._retry), ("Change model…", self._choose_model)))
            self.chat.set_busy(False)
        elif kind == "stopped":
            self.chat.add_note("Stopped.", "media-playback-stop-symbolic")
            self.chat.set_busy(False)
        elif kind == "done":
            self.chat.set_busy(False)
        if kind in ("done", "error", "stopped"):
            if self.recording:
                self.training_turns.append({"outcome": kind, "at": time.time()})
                self.training_dirty = True
                if kind == "done":
                    self._offer_rating()
            self._save_history()
        if kind == "done":
            GLib.idle_add(self._deliver_jobs)  # a job may have ended during the turn
        if not self.chat.busy:
            self.chat.focus_input()
        return False

    def _execute(self, purpose: str, code: str, cancelled: threading.Event, target: str = "chemotion",
                 tool: str = "") -> str:
        """The agent's execute_python/execute_jupyter/MCP calls: a card in the
        result panel; returns the text for the model once the user ran or rejected it."""
        # Runs in the agent's thread: GTK only through GLib.idle_add.
        pending = PendingRequest(purpose, code, target, tool)
        pending.call_id = str(getattr(self.agent, "current_call_id", "") or "")
        pending.tool_name = tool if target == "mcp" else TOOL_NAMES.get(target, "execute_python")
        GLib.idle_add(self._show_request, pending)
        while not pending.done.wait(0.2):
            if cancelled.is_set():
                GLib.idle_add(pending.abandoned)
                return "Not run: the user stopped the assistant."
        GLib.idle_add(lambda: self.chat is not None and self.chat.busy and self.chat.set_busy(True, "Working…"))
        if pending.reply is None:
            return "Not run: the user stopped the assistant."
        return pending.reply["text"]

    def _show_request(self, pending: PendingRequest) -> bool:
        if self.closed or self.results is None:
            pending.answer(False, "ChemAssistent has no open conversation; the code did not run.")
            return False
        if pending.target in ("jupyter", "job"):
            if self.jupyter is None:
                pending.answer(False, "JupyterLab is not configured; the code did not run.")
                return False
            bridge = self.jupyter
            if pending.target == "job":
                jobs, conversation = self.app.jobs, self.conversation_id
                pending.new_execution = lambda code: JobExecution(code, pending.purpose, bridge, jobs, conversation)
            else:
                pending.new_execution = lambda code: JupyterExecution(code, pending.purpose, bridge)
        elif pending.target in MCP_TARGETS:
            hub = self.mcp
            if hub is None:
                pending.answer(False, "This conversation has no MCP servers; nothing ran.")
                return False
            if pending.target == "mcp":
                tool = pending.tool

                def call(code: str, cancel: threading.Event) -> dict:
                    try:
                        timeout = load_config().execution_timeout
                    except ValueError:
                        timeout = 300
                    return hub.call(tool, code, timeout, cancel)

                action = call
            elif pending.target == "mcp-add":
                action = hub.add
            else:
                action = lambda code, _cancel: hub.remove(code)  # noqa: E731
            pending.new_execution = lambda code: McpExecution(code, action)
        else:
            exchange = self.exchange
            pending.new_execution = lambda code: Execution(code, exchange)
        # Decide about auto-run here on the main loop, with the current mode.
        if pending.target in ("mcp-add", "mcp-remove"):
            if self.auto_run != "off":
                pending.auto_reason = "MCP servers are only added or removed with your confirmation"
        elif pending.target == "mcp" and self.auto_run == "readonly":
            if self.mcp.read_only(pending.tool):
                pending.auto = "readonly"
            else:
                pending.auto_reason = "the MCP server does not mark this tool read-only"
        elif self.auto_run == "always":
            pending.auto = "always"
        elif self.auto_run == "readonly" and pending.target != "chemotion":
            pending.auto_reason = "JupyterLab code is never checked for read-only"
        elif self.auto_run == "readonly":
            ok, reason = looks_read_only(pending.code)
            if ok:
                pending.auto = "readonly"
            else:
                pending.auto_reason = reason
        if self.recording and pending.call_id:
            pending.event = training.new_event(pending.call_id, pending.tool_name, pending.target,
                                               pending.purpose, pending.code)
            self.training_events[pending.call_id] = pending.event
            self.training_dirty = True
        card = self.results.add_request(pending)
        if not pending.auto:
            self.dock.present("results")  # a waiting card is never hidden
        self.chat.add_note(f"#{card.number} {pending.purpose or 'Code'}"
                           + {"jupyter": " · JupyterLab", "job": " · JupyterLab job",
                              "mcp": " · MCP"}.get(pending.target, "")
                           + (" · auto-run" if pending.auto else ""), "system-run-symbolic")
        self.chat.set_busy(True, "Running automatically…" if pending.auto else
                           f"Waiting for you to confirm or reject the {TARGETS[pending.target][4]} in the Results panel…")
        return False

    def _on_header_press(self, _widget, event) -> bool:
        if event.button != 1:
            return False
        if event.type == Gdk.EventType._2BUTTON_PRESS:
            self.unmaximize() if self.is_maximized() else self.maximize()
        else:
            self.begin_move_drag(event.button, int(event.x_root), int(event.y_root), event.time)
        return True

    def _grow(self, then=None) -> None:
        """Fill the work area at once (an animation re-laid out the chat at
        every step) and maximize; on Wayland, which ignores client
        positioning, only maximize. `then` runs once the window has its new
        size, or after GROW_WAIT_MS."""
        area = work_area()
        self.set_resizable(True)
        if "Wayland" not in type(self.get_display()).__name__:  # GdkWaylandDisplay
            self.move(area.x, area.y)
            self.resize(area.width, area.height)
        self.maximize()
        # Estimate now; _dock_allocated() corrects it once the dock really has its size.
        self.dock.apply_sizes(area.width, max(1, area.height - HEADER_HEIGHT_GUESS))
        self.present_now()
        self.chat.focus_input()
        if then is None:
            return
        handler = 0

        def finish(*_args) -> bool:
            nonlocal handler
            if handler:
                if not self.closed:  # destroy() already dropped the handler
                    self.disconnect(handler)
                handler = 0
                then()
            return False

        def configured(_window, event) -> bool:
            if event.width >= area.width * 0.9 and event.height >= area.height * 0.9:
                finish()
            return False

        handler = self.connect("configure-event", configured)
        GLib.timeout_add(GROW_WAIT_MS, finish)

    def _on_key(self, _widget, event) -> bool:
        if event.keyval != Gdk.KEY_Escape:
            return False
        if not self.expanded:
            self.close_conversation()
            return True
        if self.agent is not None and self.agent.busy:
            self._stop()
            return True
        return False

    def close_conversation(self) -> None:
        self.closed = True
        if self.agent is not None:
            # A turn still running is saved as far as it got; restore() answers its open calls.
            self._save_history()
            self.agent.cancel()
        if self.conversation_id is not None:
            history.drop_unsaved_downloads(self.conversation_id)
        if self.layout_timer:
            GLib.source_remove(self.layout_timer)
            self.layout_timer = 0
        if self.dock is not None and self.expanded:
            self._save_layout(self.dock.layout())  # the final state, also what on_change missed
        if self.results is not None:
            self.results.close()
        if self.explorer is not None:
            self.explorer.close()
        if self.mcp is not None:
            # Ends the server programs (each may take a few seconds).
            threading.Thread(target=self.mcp.close, name="mcp-close", daemon=True).start()
        self.app.window_closed(self)
        self.destroy()


# --- the app -------------------------------------------------------------------
def load_indicator_module():
    for name in ("AyatanaAppIndicator3", "AppIndicator3"):
        try:
            gi.require_version(name, "0.1")
            return importlib.import_module(f"gi.repository.{name}")
        except (ValueError, ImportError):
            continue
    return None


class SettingSaver:
    """Saves one UI setting (save_setting(): the config lock may wait for
    another program) in a thread: one write at a time, in order, the newest
    value last; values handed in meanwhile collapse into the newest. `latest`
    is that newest value at once (a new window starts from it, written or
    not); failures are logged, never shown."""

    def __init__(self, key: str) -> None:
        self.key = key
        self.latest = None
        self._lock = threading.Lock()
        self._pending = False
        self._thread: threading.Thread | None = None

    def save(self, value) -> None:
        with self._lock:
            self.latest = value
            self._pending = True
            if self._thread is None:
                self._thread = threading.Thread(target=self._run, name=f"save-{self.key}", daemon=True)
                self._thread.start()

    def _run(self) -> None:
        while True:
            with self._lock:
                if not self._pending:
                    self._thread = None
                    return
                self._pending, value = False, self.latest
            try:
                save_setting(self.key, value)
            except (OSError, ValueError) as error:
                LOG.warning("could not save %s: %s", self.key, error)
            except Exception:  # noqa: BLE001 - the thread must go on with the next value
                LOG.exception("could not save %s", self.key)

    def flush(self, timeout: float) -> None:
        """Wait (at most `timeout` s) until the last value is written."""
        thread = self._thread
        if thread is not None:
            thread.join(timeout)


class ChemAssistentApp:
    def __init__(self, show_prompt: bool) -> None:
        self.window: AssistantWindow | None = None
        self.server = RequestServer(self)
        self.layout_saver = SettingSaver("dock_layout")
        self.show_prompt = show_prompt
        self.indicator = None
        self.last_hotkey = 0.0
        # GET /models for the conversations' model menu: None while loading or
        # after an error; loaded once per AI endpoint (ai_url, ai_token).
        self.models: list[str] | None = None
        self.models_error = ""
        self.models_key: tuple[str, str] | None = None
        # Whether a model takes images (agent.model_infos()), by id.
        self.model_vision: dict[str, bool | None] = {}
        # Background jobs (jobs.py); the watcher reports through jobs_changed().
        self.jobs = Jobs(lambda: GLib.idle_add(self.jobs_changed))
        self.menu: Gtk.Menu | None = None
        self.job_items: list[Gtk.MenuItem] = []  # the menu's entries for jobs
        self.notifications: list = []  # shown notifications (their actions need them alive)
        # The version check at a conversation's start: (url, installed tag) -> warning text ("" = fits).
        self.version_checks: dict[tuple[str, str], str] = {}
        self.version_lock = threading.Lock()

        provider = Gtk.CssProvider()
        provider.load_from_data(CSS)
        Gtk.StyleContext.add_provider_for_screen(
            Gdk.Screen.get_default(), provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION
        )
        settings = Gtk.Settings.get_default()
        if settings is not None:
            settings.set_property("gtk-application-prefer-dark-theme", True)

    def _build_menu(self) -> tuple[Gtk.Menu, Gtk.MenuItem]:
        menu = Gtk.Menu()
        ask = Gtk.MenuItem(label="Ask Chemotion…")
        ask.connect("activate", lambda *_: self.open_prompt())
        menu.append(ask)
        new = Gtk.MenuItem(label="New conversation")
        new.connect("activate", lambda *_: self.new_conversation(empty=True))
        menu.append(new)
        menu.append(Gtk.SeparatorMenuItem())
        settings = Gtk.MenuItem(label="Settings…")
        settings.connect("activate", lambda *_: open_settings())
        menu.append(settings)
        quit_item = Gtk.MenuItem(label="Quit")
        quit_item.connect("activate", lambda *_: self.quit())
        menu.append(quit_item)
        menu.show_all()
        self.menu = menu
        self._update_job_items()
        return menu, ask

    def _build_indicator(self) -> None:
        if WINDOWS:
            self._build_status_icon()
            return
        module = load_indicator_module()
        if module is None:
            LOG.warning("No AppIndicator library (gir1.2-ayatanaappindicator3-0.1); no top-bar icon")
            self.show_prompt = True
            return
        indicator = module.Indicator.new(APP_ID, PANEL_ICON, module.IndicatorCategory.APPLICATION_STATUS)
        # Finds chem-assistent-panel.svg next to this file, installed or not.
        indicator.set_icon_theme_path(str(HERE))
        indicator.set_icon_full(PANEL_ICON, "Chemotion")
        indicator.set_title("ChemAssistent")
        indicator.set_status(module.IndicatorStatus.ACTIVE)
        menu, ask = self._build_menu()
        indicator.set_menu(menu)
        # A middle click on the icon opens the prompt directly.
        indicator.set_secondary_activate_target(ask)
        self.indicator = indicator

    def _build_status_icon(self) -> None:
        """Windows: a tray icon; a left click opens the prompt, a right click the menu."""
        icon = Gtk.StatusIcon()
        try:
            from gi.repository import GdkPixbuf  # type: ignore

            icon.set_from_pixbuf(GdkPixbuf.Pixbuf.new_from_file_at_size(str(ICON_FILE), 32, 32))
        except GLib.Error:
            icon.set_from_icon_name("dialog-question")
        icon.set_tooltip_text("ChemAssistent: ask Chemotion")
        icon.set_title("ChemAssistent")
        menu, _ask = self._build_menu()
        icon.connect("activate", lambda *_: self.open_prompt())
        icon.connect("popup-menu", lambda _icon, button, when: menu.popup(None, None, None, None, button, when))
        icon.set_visible(True)
        self.menu = menu  # keep a reference
        self.indicator = icon

    def open_prompt(self) -> bool:
        """Show the running conversation, or a new prompt."""
        if self.window is not None:
            if self.window.expanded:
                self.window.present_now()
            else:
                self.window.open_prompt()
            return False
        self.window = AssistantWindow(self)
        self.window.open_prompt()
        return False

    def check_chemotion_version(self, config: Config, show) -> None:
        """Compare the server's ELN version with the installed chemotionapi in a thread and call
        `show(text)` (from that thread) for a warning. Once per (url, installed tag): later
        conversations reuse the text, also an empty one; a failed reading of the server's version
        is not cached (it may come up later)."""
        if not config.url:
            return
        key = (config.url, api_versions.installed_tag())
        with self.version_lock:
            cached = self.version_checks.get(key)
        if cached is not None:
            if cached:
                show(cached)
            return

        def worker() -> None:
            try:
                version = api_versions.server_eln_version(config.url, config.verify_tls)
            except Exception as exc:  # unreachable, no version on the page: nothing to say
                LOG.info("Chemotion version not read: %s", exc)
                return
            try:
                tags = api_versions.list_tags()
            except Exception:  # offline: judged without the release list
                tags = None
            try:
                text = api_versions.check_installed(version, tags, key[1])
            except Exception as exc:
                LOG.info("Chemotion version not checked: %s", exc)
                return
            with self.version_lock:
                self.version_checks[key] = text
            if text:
                show(text)

        threading.Thread(target=worker, name="chemotion-version", daemon=True).start()

    def load_models(self, config: Config, again: bool = False) -> None:
        """Load the model list in a thread (the KI-Toolbox needs ~15 s for it).
        CLI agents have a local list (cli_agent.cli_models())."""
        if config.agent in CLI_AGENTS:
            self.models_key, self.models, self.models_error = (config.agent, ""), cli_models(config.agent), ""
            if self.window is not None:
                self.window.models_changed()
            return
        key = (config.ai_url, config.ai_token)
        if key == self.models_key and not (again and self.models_error):
            return  # loaded, or loading
        self.models_key, self.models, self.models_error = key, None, ""
        self.model_vision = {}
        if self.window is not None:
            self.window.models_changed()
        threading.Thread(target=self._models_worker, args=(config, key), daemon=True).start()

    def vision(self, config: Config, model: str) -> bool | None:
        """Whether `model` of `config`'s endpoint takes images, None while
        unknown (the list is loading, failed, or is another endpoint's)."""
        if self.models is None or self.models_key != (config.ai_url, config.ai_token):
            return None
        return self.model_vision.get(model)

    def _models_worker(self, config: Config, key: tuple[str, str]) -> None:
        try:
            models, error = model_infos(config), ""
        except AgentError as exc:
            models, error = None, str(exc)
        except Exception as exc:
            models, error = None, f"{type(exc).__name__}: {exc}"
        GLib.idle_add(self._models_loaded, key, models, error)

    def _models_loaded(self, key: tuple[str, str], models: dict[str, dict] | None, error: str) -> bool:
        if key == self.models_key:
            self.models, self.models_error = (list(models) if models is not None else None), error
            self.model_vision = {model: info.get("vision") for model, info in (models or {}).items()}
            if self.window is not None:
                self.window.models_changed()
        return False

    # --- background jobs -------------------------------------------------------------
    def jobs_changed(self) -> bool:
        """A job started, ended or cannot be checked (jobs.Jobs.on_change)."""
        window = self.window if self.window is not None and not self.window.closed else None
        open_id = window.conversation_id if window is not None else None
        for job in self.jobs.undelivered():
            if job["conversation"] != open_id and history.load(job["conversation"]) is None:
                self.jobs.mark_delivered([job])  # its conversation was deleted
        notify = [job for job in self.jobs.undelivered()
                  if job.get("report") and job.get("wake", True) and not job.get("notified")]
        for job in notify:
            self.jobs.update(job["id"], notified=True)
        if window is not None:
            window.jobs_changed()  # delivers this conversation's reports
        for job in notify:
            if job["conversation"] != open_id or not window.is_active():
                self._notify_job(job)
        self._update_job_items()
        return False

    def _notify_job(self, job: dict) -> None:
        if Notify is None:
            return  # the menu entry is there anyway
        verb = {"done": "finished", "failed": "failed", "lost": "stopped"}.get(job["state"], job["state"])
        conversation = job["conversation"]
        try:
            if not Notify.is_initted():
                Notify.init(APP_ID)
            note = Notify.Notification.new(f"Background job {verb}", job.get("purpose") or job["id"], str(ICON_FILE))
            note.add_action("default", "Continue", lambda *_: self.open_conversation(conversation))
            note.add_action("continue", "Continue the conversation", lambda *_: self.open_conversation(conversation))
            note.connect("closed", lambda closed: closed in self.notifications and self.notifications.remove(closed))
            self.notifications.append(note)
            note.show()
        except GLib.Error as exc:
            LOG.warning("Could not show a notification: %s", exc)

    def _update_job_items(self) -> None:
        """Menu entries: finished jobs to continue, and how many still run."""
        if self.menu is None:
            return
        for item in self.job_items:
            self.menu.remove(item)
        items: list[Gtk.MenuItem] = []
        jobs = self.jobs.list()
        for job in jobs:
            if job["state"] in FINISHED and not job.get("delivered") and job.get("wake", True) and job.get("report"):
                purpose = job.get("purpose") or job["id"]
                purpose = purpose if len(purpose) <= 50 else purpose[:49] + "…"
                item = Gtk.MenuItem(label=f"Job {job['state']}: {purpose} – continue…")
                item.connect("activate", lambda _item, conversation=job["conversation"]:
                             self.open_conversation(conversation))
                items.append(item)
        running = sum(job["state"] in ACTIVE for job in jobs)
        if running:
            item = Gtk.MenuItem(label=f"{running} background job{'s' * (running != 1)} running")
            item.set_sensitive(False)
            items.append(item)
        if items:
            items.insert(0, Gtk.SeparatorMenuItem())
        for index, item in enumerate(items):
            self.menu.insert(item, 2 + index)  # after "New conversation"
            item.show()
        self.job_items = items

    def open_conversation(self, conversation_id: str) -> bool:
        """Continue a conversation from the history (a job of it ended)."""
        window = self.window if self.window is not None and not self.window.closed else None
        if window is not None and window.conversation_id == conversation_id:
            window.present_now()
            return False
        if window is not None and window.agent is not None and (window.agent.busy or window.results.waiting()):
            # Do not end a conversation that is working or waiting for the user.
            window.present_now()
            window.chat.add_note("A background job of another conversation ended.", "preferences-system-time-symbolic",
                                 actions=(("Switch to it", lambda: self._switch_to(conversation_id)),))
            return False
        self._switch_to(conversation_id)
        return False

    def _switch_to(self, conversation_id: str) -> None:
        if self.window is not None:
            self.window.close_conversation()
        self.window = AssistantWindow(self)
        self.window.open_prompt()
        self.window.resume(conversation_id)

    def _bridge_window(self, session: str) -> AssistantWindow | None:
        """The open window whose CLI agent has this session token."""
        window = self.window
        agent = window.agent if window is not None else None
        if (not isinstance(agent, CliAgent) or window.closed
                or not secrets.compare_digest(agent.session_token, session)):
            return None
        return window

    def execute_for_bridge(self, session: str, purpose: str, code: str, target: str = "chemotion",
                           tool: str = "") -> str:
        """A CLI agent's execute_python or MCP call (mcp_bridge.py; in a server
        thread): the same card as the built-in agent's, if `session` belongs to
        the open conversation."""
        window = self._bridge_window(session)
        if window is None:
            return "Not run: this ChemAssistent conversation is closed."
        if target not in ("chemotion",) + MCP_TARGETS:
            return f"Not run: unknown target {target}."
        if target in ("mcp-add", "mcp-remove") and not window.agent.mcp_admin:
            return "Not run: MCP servers can only be changed in a turn whose message starts with /mcp."
        if not code.strip():
            return "No code given."
        return window._execute(purpose, code, window.agent.cancelled, target, tool)

    def mcp_for_bridge(self, session: str, kind: str) -> dict:
        """mcp_bridge.py's {"type": "mcp_tools"} (starts the servers) or "mcp_list"."""
        window = self._bridge_window(session)
        hub = window.mcp if window is not None else None
        if hub is None:
            return {"tools": [], "text": "This ChemAssistent conversation is closed."}
        if kind == "mcp_list":
            return {"text": hub.describe()}
        if hub.waiting():
            GLib.idle_add(lambda: window.chat is not None and window.chat.busy
                          and window.chat.set_busy(True, "Starting the MCP servers…"))
        for problem in hub.start(window.agent.cancelled):
            GLib.idle_add(window._on_agent_event, "warning", problem)
        return {"tools": hub.mcp_tools()}

    def new_conversation(self, empty: bool = False) -> None:
        """Close the open conversation; then the small prompt, or with `empty` the empty conversation view."""
        if self.window is not None:
            self.window.close_conversation()
        if not empty:
            self.open_prompt()
            return
        if self.window is None:
            self.window = AssistantWindow(self)
            self.window.open_prompt()  # shows the prompt page (and its error if the setup is incomplete)
        self.window.start_empty()

    def window_closed(self, window: AssistantWindow) -> None:
        if self.window is window:
            self.window = None

    def hotkey_pressed(self) -> bool:
        now = time.monotonic()
        if now - self.last_hotkey <= HOTKEY_DOUBLE_S:
            self.last_hotkey = 0.0
            self.open_prompt()
        else:
            self.last_hotkey = now
        return False

    def _register_hotkey(self) -> None:
        """GNOME: (re)write the custom shortcut, so it runs this copy's hotkey.py.
        Windows: RegisterHotKey (a change in the settings needs a restart)."""
        accelerator = str(read_raw_config(secrets=False).get("hotkey") or "").strip()
        if not WINDOWS:
            try:
                problem = hotkey.register_gnome(accelerator)
            except Exception as exc:  # dconf/D-Bus trouble must not stop the app
                problem = f"Could not set the GNOME shortcut: {exc}"
            if problem:
                LOG.warning(problem)
            return
        if not accelerator:
            return
        keyval, modifiers = Gtk.accelerator_parse(accelerator)
        key = hotkey.virtual_key(Gdk.keyval_name(keyval) or "") if keyval else None
        if key is None:
            LOG.warning("Hotkey %r is not supported on Windows (use space, a-z, 0-9 or F1-F12)", accelerator)
            return
        flags = 0
        for mask, flag in ((Gdk.ModifierType.CONTROL_MASK, hotkey.MOD_CONTROL),
                           (Gdk.ModifierType.SHIFT_MASK, hotkey.MOD_SHIFT),
                           (Gdk.ModifierType.MOD1_MASK, hotkey.MOD_ALT),
                           (Gdk.ModifierType.SUPER_MASK, hotkey.MOD_WIN)):
            if modifiers & mask:
                flags |= flag
        hotkey.listen_windows(flags, key, lambda: GLib.idle_add(self.hotkey_pressed))

    def quit(self) -> bool:
        if self.window is not None:
            self.window.close_conversation()
        self.layout_saver.flush(SAVE_FLUSH_S)  # its thread dies with the process
        self.server.close()
        Gtk.main_quit()
        return False

    def run(self) -> None:
        self.server.start()
        self.jobs.start()
        self._build_indicator()
        self._register_hotkey()
        if signal_add is not None:
            for signum in (signal.SIGINT, signal.SIGTERM):
                signal_add(GLib.PRIORITY_DEFAULT, signum, self.quit)
        if self.show_prompt:
            GLib.idle_add(self.open_prompt)
        LOG.info("ChemAssistent running; config %s, workspace %s", CONFIG_FILE, WORKSPACE_DIR)
        Gtk.main()


def _migrate_secrets() -> None:
    """Older versions kept the passwords and tokens in config.json."""
    try:
        if migrate_secrets():
            LOG.info("Moved the passwords and tokens from %s into the system keyring.", CONFIG_FILE)
    except OSError as exc:
        LOG.warning("Could not move the passwords and tokens into the system keyring: %s", exc)


def main() -> None:
    log_format = "%(asctime)s %(levelname)s %(name)s: %(message)s"
    if WINDOWS:
        # pythonw has no console and there is no journal: log to a file.
        from logging.handlers import RotatingFileHandler

        STATE_DIR.mkdir(parents=True, exist_ok=True)
        handler = RotatingFileHandler(STATE_DIR / "app.log", maxBytes=1_000_000, backupCount=1, encoding="utf-8")
        logging.basicConfig(level=logging.INFO, format=log_format, handlers=[handler])
    else:
        logging.basicConfig(level=logging.INFO, format=log_format)
    show_prompt = "--show" in sys.argv[1:]
    if RequestServer.signal_running_instance():
        print("ChemAssistent is already running; it opens the prompt.")
        return
    GLib.set_prgname(APP_ID)
    if WINDOWS:
        app_control.write_pid()
    # The keyring may ask to be unlocked: the main loop waits for it at most
    # MAIN_THREAD_KEYRING_WAIT_S (then a conversation says it is not readable
    # yet), the migration in a thread as long as it takes.
    limit_main_thread_wait(MAIN_THREAD_KEYRING_WAIT_S)
    threading.Thread(target=_migrate_secrets, name="migrate-secrets", daemon=True).start()
    try:
        ChemAssistentApp(show_prompt).run()
    except Exception:
        LOG.exception("ChemAssistent failed")  # on Windows nobody sees the output
        raise
    finally:
        if WINDOWS:
            app_control.remove_pid()


if __name__ == "__main__":
    main()
