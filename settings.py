from __future__ import annotations

import dataclasses
import os
import threading
import webbrowser
from pathlib import Path

import gi

gi.require_version("Gtk", "3.0")

from gi.repository import GLib, Gtk, Pango  # type: ignore  # noqa: E402

import api_versions  # noqa: E402
import app_control  # noqa: E402
import history  # noqa: E402
import hotkey  # noqa: E402
import issues  # noqa: E402
import lessons  # noqa: E402
import training  # noqa: E402
import mcp_client  # noqa: E402
from agent import AgentError, list_models  # noqa: E402
from cli_agent import check_command, cli_models  # noqa: E402
from config import (  # noqa: E402
    AGENT_KEYS, AGENT_LABELS, AGENTS, AUTO_RUN_LABELS, AUTO_RUN_MODES, CLI_AGENTS, CONFIG_FILE,
    DEFAULT_JUPYTER_FOLDER, EXAMPLE, GEMINI_URL, KI_TOOLBOX_URL, OLLAMA_URL, TOKEN_ENVS, Config, agent_of,
    agent_token, ai_problem, MAIN_THREAD_KEYRING_WAIT_S, SECRET_KEYS, config_problem, jupyter_folder,
    jupyter_problem, limit_main_thread_wait, mcp_server_problem, mcp_servers, normalize_mcp_server, WINDOWS,
    read_raw_config, save_raw_config, storage_location, uses_keyring,
)
from jupyter import JupyterClient, JupyterError, split_url  # noqa: E402
from model_picker import ModelEntry  # noqa: E402


PRGNAME = "chem-assistent-settings"
ICON_FILE = Path(__file__).with_name("chem-assistent.svg")
# The URL field paused this long: read the server's ELN version.
DETECT_DELAY_MS = 800

# The URL offered in the agents' URL field.
AGENT_URLS = {"api": KI_TOOLBOX_URL, "gemini": GEMINI_URL, "ollama": OLLAMA_URL}
# What the settings say below the agent's fields.
AGENT_NOTES = {
    "api": f"Any OpenAI-compatible API. KIT KI-Toolbox: create an API key at {KI_TOOLBOX_URL.split('/api')[0]}.",
    "gemini": "Google's Gemini API. Create an API key at https://aistudio.google.com/apikey; "
              "“Load models” lists the models it may use.",
    "ollama": "A local Ollama (ollama serve); “Load models” lists the models you pulled. "
              "Pick one that supports tool calls.",
    "claude": "Uses your Claude Code login (run claude once in a terminal to sign in). Its own tools "
              "are switched off: like the built-in agent it reads the workspace and the attachments, "
              "and its code runs only through the result panel. Empty model: Claude Code's default.",
    "codex": "Uses your Codex login (codex login). Its shell and web tools are switched off: like the "
             "built-in agent it reads the workspace and the attachments, and its code runs only "
             "through the result panel. Empty model: Codex's default.",
}
# Shown (and kept, unlike AGENT_NOTES) while the agent is chosen; Pango markup.
AGENT_WARNINGS = {
    "gemini": "<b>⚠ Gemini API keys can be free of charge (without billing).</b> According to "
              "<a href=\"https://ai.google.dev/gemini-api/terms\">Google's terms</a>, Google may use "
              "what you send to the free Gemini API, and the answers, to improve and train its models, "
              "and human reviewers may read them: that includes the ELN data the assistant reads. "
              "Do not use a free key for confidential or unpublished data. (The terms make an exception "
              "for the EEA, Switzerland and the UK, where the paid-service data terms apply to the free "
              "tier too.)",
}

# key, label, lower bound, upper bound (the same lower bounds load_config() clamps to)
NUMBER_FIELDS = (
    ("execution_timeout", "Max. run time per snippet (seconds)", 10, 86400),
    ("prompt_width", "Prompt width", 360, 4000),
)


class SettingsWindow(Gtk.Window):
    def __init__(self) -> None:
        super().__init__(title="ChemAssistent Settings")
        self.set_border_width(18)
        self.set_default_size(560, -1)
        try:
            self.set_icon_from_file(str(ICON_FILE))
        except GLib.Error:
            pass
        self.connect("destroy", Gtk.main_quit)

        self.data = read_raw_config()
        # The secret fields are empty then; _recover_secrets() must read them before a save.
        self.keyring_failed = bool(self.data.keyring_problem)
        self.testing = False
        self.saving = False
        self.note_request = 0  # _update_secret_note(): the toggle its worker answers

        # One tab per topic: the whole form does not fit on small screens.
        self.notebook = Gtk.Notebook()
        grid, row = self._page("Chemotion"), 0

        self.url = Gtk.Entry(hexpand=True)
        self.url.set_placeholder_text(EXAMPLE["url"])
        self.url.set_text(str(self.data.get("url", "")))
        row = self._add_row(grid, row, "Chemotion URL", self.url)

        self.user = Gtk.Entry(hexpand=True)
        self.user.set_placeholder_text("Abbreviation or e-mail")
        self.user.set_text(str(self.data.get("user", "")))
        row = self._add_row(grid, row, "User", self.user)

        self.password = self._secret_entry(str(self.data.get("password", "")))
        row = self._add_row(grid, row, "Password", self.password)

        # The ELN API token (chemtoken_…): tried first; user and password are
        # then only the fallback (chemotion_runner.login()).
        self.chemotion_token = self._secret_entry(str(self.data.get("chemotion_token") or ""))
        self.chemotion_token.set_placeholder_text("Optional: chemtoken_… (used before user and password)")
        row = self._add_row(grid, row, "API token", self.chemotion_token)
        note = Gtk.Label(
            label="Create one in Chemotion under Account & Profile → Account → Authentication Token "
                  "(the ELN asks for two-factor authentication first). With a token, user and "
                  "password are only used when the token is refused.",
            xalign=0, wrap=True, max_width_chars=60,
        )
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 1, row, 1, 1)
        row += 1

        if os.environ.get("CHEMOTION_PASSWORD"):
            note = Gtk.Label(
                label="CHEMOTION_PASSWORD is set in the environment and overrides this password.",
                xalign=0,
                wrap=True,
            )
            note.get_style_context().add_class("dim-label")
            grid.attach(note, 1, row, 1, 1)
            row += 1

        # Passwords and tokens of all tabs (config.SECRET_KEYS).
        self.use_keyring = Gtk.Switch(halign=Gtk.Align.START)
        self.use_keyring.set_active(uses_keyring(self.data))
        self.use_keyring.set_tooltip_text("Off: all passwords and tokens are saved in plain text in "
                                          f"{CONFIG_FILE} (readable only by you), and removed from the keyring.")
        self.use_keyring.connect("notify::active", lambda *_: self._update_secret_note())
        row = self._add_row(grid, row, "Use the system keyring", self.use_keyring)
        self.secret_note = Gtk.Label(xalign=0, wrap=True, max_width_chars=60, selectable=True)
        self.secret_note.get_style_context().add_class("dim-label")
        grid.attach(self.secret_note, 1, row, 1, 1)
        row += 1
        self._update_secret_note()

        self.verify_tls = Gtk.Switch(halign=Gtk.Align.START)
        self.verify_tls.set_active(bool(self.data.get("verify_tls", True)))
        row = self._add_row(grid, row, "Verify TLS certificate", self.verify_tls)

        self.test_button = Gtk.Button(label="Test connection", halign=Gtk.Align.START)
        self.test_button.set_tooltip_text("Log in to Chemotion with these settings")
        self.test_button.connect("clicked", self._on_test)
        grid.attach(self.test_button, 1, row, 1, 1)
        row += 1

        # The chemotion_api release in the workspace (setup_workspace.sh, a
        # bash script); the Windows bundle comes with its own.
        installed = api_versions.installed_label()
        # What the server runs (server_eln_version(), a thread) and the user's own choice.
        self.eln_detected, self.eln_error, self.eln_url = "", "", ""
        self.detect_request = 0  # _detect_eln(): the URL its worker answers
        self.detect_timer = 0
        self.api_choice: str | None = None  # combo id the user picked; None: the detected / installed one
        self.api_filling = False
        self.api_install_text = ""
        self.api_busy, self.api_tags, self.api_branches, self.api_error = True, [], [], ""
        self.api_note = Gtk.Label(xalign=0, wrap=True, max_width_chars=60, selectable=True)
        self.api_note.get_style_context().add_class("dim-label")
        if WINDOWS:
            self.api_busy = False
            version_label = Gtk.Label(label=installed or "unknown", xalign=0, selectable=True)
            row = self._add_row(grid, row, "chemotion_api version", version_label)
        else:
            self.api_version = Gtk.ComboBoxText(hexpand=True)
            self.api_version.connect("changed", self._on_api_choice)
            self.api_install_button = Gtk.Button(label="Install", sensitive=False)
            self.api_install_button.set_tooltip_text(
                "Install the newest chemotionapi release for this Chemotion version (in developer mode: "
                "this release, or the head of this branch) and rebuild the API reference for the assistant. "
                "Applies to the next snippet and the next conversation.")
            self.api_install_button.connect("clicked", self._on_install_api)
            version_box = Gtk.Box(spacing=8)
            version_box.pack_start(self.api_version, True, True, 0)
            version_box.pack_start(self.api_install_button, False, False, 0)
            row = self._add_row(grid, row, "Chemotion version", version_box)
            self.api_row_label = grid.get_child_at(0, row - 1)  # "chemotion_api version" in developer mode
        grid.attach(self.api_note, 1, row, 1, 1)
        row += 1
        self._update_api_note()
        if not WINDOWS:
            threading.Thread(target=self._api_tags_worker, daemon=True).start()
        self.url.connect("changed", lambda *_: self._schedule_detect())
        self._detect_eln()

        grid, row = self._page("AI agent", "The built-in agent against an OpenAI-compatible API, Google "
                                           "Gemini or Ollama, or a CLI agent."), 1

        # Every agent keeps its own url/token/model/command (config.AGENT_KEYS);
        # the fields below show the chosen one's.
        self.agent_values = {key: str(self.data.get(key) or "") for keys in AGENT_KEYS.values()
                             for key in keys.values()}
        self.current_agent = agent_of(self.data)
        self.agent = Gtk.ComboBoxText()
        for agent in AGENTS:
            self.agent.append_text(AGENT_LABELS[agent])
        self.agent.set_active(AGENTS.index(self.current_agent))
        self.agent.connect("changed", lambda *_: self._on_agent_changed())
        row = self._add_row(grid, row, "Agent", self.agent)
        self.agent_rows: dict[str, tuple[Gtk.Widget, Gtk.Widget]] = {}

        # The KI-Toolbox (or Ollama) is offered in the list; any other URL can be typed.
        self.ai_url = Gtk.ComboBoxText.new_with_entry()
        self.ai_url.set_hexpand(True)
        row = self._add_agent_row(grid, row, "url", "API URL", self.ai_url)

        self.ai_token = self._secret_entry("")
        row = self._add_agent_row(grid, row, "token", "API token", self.ai_token)

        self.command = Gtk.Entry(hexpand=True)
        self.command.set_placeholder_text("Name on the PATH or full path")
        self.check_button = Gtk.Button(label="Check")
        self.check_button.set_tooltip_text("Run the program with --version")
        self.check_button.connect("clicked", lambda *_: self._check_command())
        command_row = Gtk.Box(spacing=6)
        command_row.pack_start(self.command, True, True, 0)
        command_row.pack_start(self.check_button, False, False, 0)
        row = self._add_agent_row(grid, row, "command", "Command", command_row)

        # The entry keeps any model id usable, also before the list is loaded;
        # its button opens the known models with a search field.
        self.ai_model = ModelEntry()
        self.models_button = Gtk.Button(label="Load models")
        self.models_button.set_tooltip_text("Ask the API for its models (also tests URL and token)")
        self.models_button.connect("clicked", lambda *_: self._load_models())
        self.models_button.set_no_show_all(True)
        model_row = Gtk.Box(spacing=6)
        model_row.pack_start(self.ai_model, True, True, 0)
        model_row.pack_start(self.models_button, False, False, 0)
        row = self._add_row(grid, row, "Model", model_row)

        self.ai_note = Gtk.Label(xalign=0, wrap=True, max_width_chars=60)
        self.ai_note.get_style_context().add_class("dim-label")
        grid.attach(self.ai_note, 1, row, 1, 1)
        row += 1
        self.ai_warning = Gtk.Label(xalign=0, wrap=True, max_width_chars=60)
        self.ai_warning.set_no_show_all(True)  # only _show_agent() shows it
        grid.attach(self.ai_warning, 1, row, 1, 1)
        row += 1
        self.loading_models = False
        self.checking = False
        self._show_agent()

        jupyter_grid = self._page("JupyterLab", "Optional: analyses (RDKit, pandas, plots, ...) in your JupyterLab.")
        run_grid, run_row = self._page("Running code"), 0
        self._build_mcp_page(self._page(
            "MCP servers",
            "Tools from other programs for the assistant (Model Context Protocol): files, databases, web "
            "search, other services. Every tool call shows up in the result panel like code. You can also "
            "let the assistant add a server: start a message with /mcp, e.g. “/mcp add a server for the "
            "files in my Documents folder”."))
        grid, row = self._page("General"), 0

        self.hotkey = Gtk.Entry(hexpand=True)
        self.hotkey.set_placeholder_text("Off (e.g. <Control>space)")
        self.hotkey.set_text(str(self.data.get("hotkey") or ""))
        row = self._add_row(grid, row, "Global hotkey", self.hotkey)
        note = Gtk.Label(
            label="Press it twice quickly to open the prompt from anywhere. While it is set, "
                  "a single press no longer reaches other programs (e.g. completion in editors). "
                  "Empty turns it off." + (" Applies after restarting the app." if WINDOWS else ""),
            xalign=0, wrap=True, max_width_chars=60,
        )
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 1, row, 1, 1)
        row += 1

        self.spins: dict[str, Gtk.SpinButton] = {}
        for key, label, lower, upper in NUMBER_FIELDS:
            spin = Gtk.SpinButton.new_with_range(lower, upper, 1)
            spin.set_halign(Gtk.Align.START)
            spin.set_value(self._int_value(key, lower))
            self.spins[key] = spin
            if key == "execution_timeout":
                timeout_row = (label, spin)  # on "Running code", below the mode
            else:
                row = self._add_row(grid, row, label, spin)

        general_grid, general_row = grid, row
        grid, row = jupyter_grid, 1

        self.jupyter_url = Gtk.Entry(hexpand=True)
        self.jupyter_url.set_placeholder_text("Off (e.g. http://localhost:8888/lab?token=…)")
        self.jupyter_url.set_text(str(self.data.get("jupyter_url") or ""))
        row = self._add_row(grid, row, "JupyterLab URL", self.jupyter_url)
        self.jupyter_token = self._secret_entry(str(self.data.get("jupyter_token") or ""))
        self.jupyter_token.set_placeholder_text("Token (or a password below)")
        row = self._add_row(grid, row, "Token", self.jupyter_token)
        self.jupyter_password = self._secret_entry(str(self.data.get("jupyter_password") or ""))
        self.jupyter_password.set_placeholder_text("Password, if the server uses one instead of a token")
        row = self._add_row(grid, row, "Password", self.jupyter_password)
        self.jupyter_folder = Gtk.Entry(hexpand=True)
        self.jupyter_folder.set_placeholder_text(DEFAULT_JUPYTER_FOLDER)
        self.jupyter_folder.set_text(str(self.data.get("jupyter_folder") or ""))
        row = self._add_row(grid, row, "Folder in Jupyter", self.jupyter_folder)
        self.jupyter_verify_tls = Gtk.Switch(halign=Gtk.Align.START)
        self.jupyter_verify_tls.set_active(bool(self.data.get("jupyter_verify_tls", True)))
        row = self._add_row(grid, row, "Verify TLS certificate", self.jupyter_verify_tls)
        self.jupyter_test_button = Gtk.Button(label="Test JupyterLab")
        self.jupyter_test_button.connect("clicked", lambda *_: self._test_jupyter())
        self.jupyter_test_button.set_halign(Gtk.Align.START)
        grid.attach(self.jupyter_test_button, 1, row, 1, 1)
        row += 1
        self.jupyter_note = Gtk.Label(
            label="Each conversation gets a folder with a notebook there; files the assistant "
                  "exchanges between Chemotion and Jupyter go through it.",
            xalign=0, wrap=True, max_width_chars=60,
        )
        self.jupyter_note.get_style_context().add_class("dim-label")
        grid.attach(self.jupyter_note, 0, row, 2, 1)
        row += 1
        self.testing_jupyter = False

        grid, row = run_grid, run_row
        self.auto_run = Gtk.ComboBoxText()
        for mode in AUTO_RUN_MODES:
            self.auto_run.append_text(AUTO_RUN_LABELS[mode])
        current = str(self.data.get("auto_run") or "off")
        self.auto_run.set_active(AUTO_RUN_MODES.index(current) if current in AUTO_RUN_MODES else 0)
        row = self._add_row(grid, row, "Run the assistant's code", self.auto_run)
        note = Gtk.Label(
            label="Auto-run starts a snippet without your confirmation; you can still stop it while "
                  "it runs. “Read-only code” still asks for anything that creates, changes or deletes "
                  "data, or writes files. New conversations start with this mode; the menu in a "
                  "conversation's header can change it while it is open.",
            xalign=0, wrap=True, max_width_chars=60,
        )
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 0, row, 2, 1)
        row += 1
        row = self._add_row(grid, row, *timeout_row)

        grid, row = self._page("Developer", "For developers of chemotion_api."), 1
        self.developer_mode = Gtk.Switch(halign=Gtk.Align.START)
        self.developer_mode.set_active(bool(self.data.get("developer_mode", False)))
        if not WINDOWS:
            self.developer_mode.connect("notify::active", lambda *_: self._fill_api_versions())
        row = self._add_row(grid, row, "Developer mode", self.developer_mode)
        note = Gtk.Label(
            label="The assistant reports every bug it finds in chemotion_api as an issue of "
                  f"{issues.REPO} on GitHub, with the date, the AI model, the Chemotion instance "
                  "(URL, version) and the chemotion_api branch. "
                  + ("" if WINDOWS else "The Chemotion tab also offers the branches of chemotion_api. ")
                  + "Applies to the next conversation.",
            xalign=0, wrap=True, max_width_chars=60,
        )
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 1, row, 1, 1)
        row += 1
        self.github_token = self._secret_entry(str(self.data.get("github_token") or ""))
        self.github_token.set_placeholder_text("Optional: creates the issues directly")
        row = self._add_row(grid, row, "GitHub token", self.github_token)
        token_button = Gtk.Button(label="Create token on GitHub…")
        token_button.set_tooltip_text(
            "Opens GitHub's form for a fine-grained token, filled in with only “Issues: read and write”. "
            f"Choose “Only select repositories” → {issues.REPO.split('/')[1]} there."
        )
        token_button.connect("clicked", lambda *_: webbrowser.open(issues.token_url()))
        classic_button = Gtk.Button(label="Classic token…")
        classic_button.set_tooltip_text(
            f"For non-members of {issues.REPO.split('/')[0]}: GitHub's form for a classic token with public_repo "
            "(fine-grained tokens cannot write to public repositories of other organizations)."
        )
        classic_button.connect("clicked", lambda *_: webbrowser.open(issues.classic_token_url()))
        token_buttons = Gtk.Box(spacing=8)
        token_buttons.pack_start(token_button, False, False, 0)
        token_buttons.pack_start(classic_button, False, False, 0)
        grid.attach(token_buttons, 1, row, 1, 1)
        row += 1
        note = Gtk.Label(
            label="A fine-grained token with “Issues: read and write” on the repository: the button fills "
                  f"in everything but the repository (choose “Only select repositories” → {issues.REPO}); "
                  f"it works if you are a member of {issues.REPO.split('/')[0]}. Otherwise a classic token "
                  f"with public_repo. Without a token, every report is saved in {issues.ISSUES_DIR} and the "
                  "assistant gives you a link to GitHub's new-issue form, filled in, to submit it yourself.",
            xalign=0, wrap=True, max_width_chars=60,
        )
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 1, row, 1, 1)
        row += 1

        grid, row = general_grid, general_row
        self.history_access = Gtk.Switch(halign=Gtk.Align.START)
        self.history_access.set_active(bool(self.data.get("history_access", False)))
        self.history_access.set_tooltip_text(
            "On: when you ask about earlier conversations, the assistant may search and read the saved "
            "ones (all of them, also those held with another model); what it reads goes to the AI model. "
            "It never reads them on its own.")
        row = self._add_row(grid, row, "Assistant may read earlier conversations", self.history_access)
        self.clear_history_button = Gtk.Button(label="Clear history")
        self.clear_history_button.set_tooltip_text(f"Delete the saved conversations in {history.HISTORY_DIR}")
        self.clear_history_button.connect("clicked", self._on_clear_history)
        self.history_note = Gtk.Label(xalign=0)
        self.history_note.get_style_context().add_class("dim-label")
        history_row = Gtk.Box(spacing=10)
        history_row.pack_start(self.clear_history_button, False, False, 0)
        history_row.pack_start(self.history_note, False, False, 0)
        row = self._add_row(grid, row, "Conversation history", history_row)
        self._update_history_note()

        self.training_data = Gtk.Switch(halign=Gtk.Align.START)
        self.training_data.set_active(bool(self.data.get("training_data", False)))
        row = self._add_row(grid, row, "Record teaching data (built-in agent)", self.training_data)
        training_info = Gtk.Label(
            label="Stores whole conversations of the built-in agent (not the CLI agents) for training smaller "
                  "models: including ELN data the assistant saw, the code, your Run, Edit and Reject decisions "
                  f"and your ratings. It stays on this computer in {training.TRAINING_DIR} until you export it. "
                  "The export removes the Chemotion URL, your login and local paths, but not the ELN data "
                  "itself (names, structures, values): check it before sharing.",
            xalign=0, wrap=True, max_width_chars=60)
        training_info.get_style_context().add_class("dim-label")
        grid.attach(training_info, 1, row, 1, 1)
        row += 1
        self.training_note = Gtk.Label(xalign=0, wrap=True, max_width_chars=60, selectable=True)
        self.training_note.get_style_context().add_class("dim-label")
        self.export_button = Gtk.Button(label="Export training data…")
        self.export_button.connect("clicked", self._on_export_training)
        self.delete_training_button = Gtk.Button(label="Delete training data")
        self.delete_training_button.connect("clicked", self._on_delete_training)
        training_row = Gtk.Box(spacing=10)
        training_row.pack_start(self.export_button, False, False, 0)
        training_row.pack_start(self.delete_training_button, False, False, 0)
        training_row.pack_start(self.training_note, False, False, 0)
        row = self._add_row(grid, row, "Teaching data", training_row)
        self._update_training_note()

        grid = self._page("Lessons", "What the assistant learned about its tools (chemotion_api, packages, "
                                     "JupyterLab): every conversation gets these notes. The assistant adds "
                                     "them after it fixed a failing snippet; edit or delete what is wrong.")
        self.lessons_text = lessons.read_text()
        self.lessons_view = Gtk.TextView(monospace=True, wrap_mode=Gtk.WrapMode.WORD_CHAR,
                                         left_margin=6, right_margin=6, top_margin=6, bottom_margin=6)
        self.lessons_view.get_buffer().set_text(self.lessons_text)
        scroller = Gtk.ScrolledWindow(hexpand=True, vexpand=True, min_content_height=260)
        scroller.set_shadow_type(Gtk.ShadowType.IN)
        scroller.add(self.lessons_view)
        grid.attach(scroller, 0, 1, 2, 1)
        self.clear_lessons_button = Gtk.Button(label="Clear lessons", halign=Gtk.Align.START)
        self.clear_lessons_button.set_tooltip_text(f"Delete all lessons in {lessons.LESSONS_FILE}")
        self.clear_lessons_button.connect("clicked", self._on_clear_lessons)
        grid.attach(self.clear_lessons_button, 0, 2, 1, 1)

        # The secret fields by config key; the agents' tokens are in
        # agent_values (each belongs to one agent). _recover_secrets() must fill every one.
        self.secret_entries = {"password": self.password, "chemotion_token": self.chemotion_token,
                               "jupyter_token": self.jupyter_token,
                               "jupyter_password": self.jupyter_password, "github_token": self.github_token}
        self.token_keys = {keys["token"]: agent for agent, keys in AGENT_KEYS.items() if "token" in keys}
        assert set(self.secret_entries) | set(self.token_keys) == set(SECRET_KEYS)

        # max_width_chars keeps a long message from widening the window.
        self.status = Gtk.Label(xalign=0, wrap=True, selectable=True, max_width_chars=60)
        self.status.set_text(str(CONFIG_FILE))
        self.status.get_style_context().add_class("dim-label")
        if self.keyring_failed:
            self.status.set_text(f"Could not read the passwords and tokens from the system keyring "
                                 f"({self.data.keyring_problem}). Unlock it: Save reads it again first.")

        close_button = Gtk.Button(label="Close")
        close_button.connect("clicked", lambda *_: self.destroy())
        self.save_button = save_button = Gtk.Button(label="Save")
        save_button.get_style_context().add_class("suggested-action")
        save_button.connect("clicked", self._on_save)

        self.service_button = Gtk.Button()
        self.service_button.set_tooltip_text(
            "Stops or starts the installed top-bar app. "
            "A copy started with python app.py is not affected."
        )
        self.service_button.connect("clicked", self._on_service_toggle)

        buttons = Gtk.Box(spacing=8)
        buttons.pack_start(self.service_button, False, False, 0)
        buttons.pack_end(save_button, False, False, 0)
        buttons.pack_end(close_button, False, False, 0)

        box = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=16)
        box.pack_start(self.notebook, True, True, 0)
        box.pack_start(self.status, False, False, 0)
        box.pack_start(buttons, False, False, 0)
        self.add(box)
        self._update_service_button()
        if self.current_agent in CLI_AGENTS:
            self._check_command()
        elif "token" not in AGENT_KEYS[self.current_agent] or agent_token(self.data, self.current_agent):
            self._load_models()

    def _page(self, title: str, intro: str = "") -> Gtk.Grid:
        """A new tab with a form grid; `intro` goes into its first row."""
        grid = Gtk.Grid(column_spacing=12, row_spacing=10, border_width=14)
        if intro:
            note = Gtk.Label(label=intro, xalign=0, wrap=True, max_width_chars=60)
            note.get_style_context().add_class("dim-label")
            grid.attach(note, 0, 0, 2, 1)
        self.notebook.append_page(grid, Gtk.Label(label=title))
        return grid

    @staticmethod
    def _add_row(grid: Gtk.Grid, row: int, text: str, widget: Gtk.Widget) -> int:
        label = Gtk.Label(label=text, xalign=0)
        grid.attach(label, 0, row, 1, 1)
        grid.attach(widget, 1, row, 1, 1)
        return row + 1

    def _add_agent_row(self, grid: Gtk.Grid, row: int, field: str, text: str, widget: Gtk.Widget) -> int:
        """A row only some agents have (`field` of config.AGENT_KEYS); _show_agent() shows it."""
        row = self._add_row(grid, row, text, widget)
        label = grid.get_child_at(0, row - 1)
        for item in (label, widget):
            item.show_all()  # its children; the row itself only through _show_agent()
            item.set_no_show_all(True)  # the window's show_all() must not show it
        self.agent_rows[field] = (label, widget)
        return row

    # --- agent ----------------------------------------------------------------
    def _agent_fields(self) -> dict[str, str]:
        """The visible fields' values, by AGENT_KEYS field."""
        return {
            "url": self.ai_url.get_child().get_text().strip().rstrip("/"),
            "token": self.ai_token.get_text().strip(),
            "command": self.command.get_text().strip(),
            "model": self.ai_model.get_text(),
        }

    def _store_agent_fields(self) -> None:
        fields = self._agent_fields()
        for field, key in AGENT_KEYS[self.current_agent].items():
            self.agent_values[key] = fields[field]

    def _on_agent_changed(self) -> None:
        active = self.agent.get_active()
        if active not in range(len(AGENTS)) or AGENTS[active] == self.current_agent:
            return
        self._store_agent_fields()
        self.current_agent = AGENTS[active]
        self._show_agent()
        self.resize(self.get_size()[0], 1)  # shrink to the new fields
        if self.current_agent in CLI_AGENTS:
            self._check_command()

    def _show_agent(self) -> None:
        """Fill and show the fields of the chosen agent."""
        agent = self.current_agent
        keys = AGENT_KEYS[agent]
        for field, (label, widget) in self.agent_rows.items():
            for item in (label, widget):
                item.set_visible(field in keys)
        self.ai_url.remove_all()
        url = AGENT_URLS.get(agent, "")
        if url:
            self.ai_url.append_text(url)
        self.ai_url.get_child().set_placeholder_text(url)
        self.ai_url.get_child().set_text(self.agent_values.get(keys.get("url", ""), ""))
        self.ai_token.set_text(self.agent_values.get(keys.get("token", ""), ""))
        env = TOKEN_ENVS.get(agent, "")
        self.ai_token.set_placeholder_text(f"From {env}" if env and os.environ.get(env) else "API key (Bearer token)")
        self.command.set_text(self.agent_values.get(keys.get("command", ""), ""))
        self.ai_model.set_text(self.agent_values.get(keys["model"], ""))
        self.ai_model.set_models([model for model in cli_models(agent) if model] if agent in CLI_AGENTS else [])
        self.ai_model.set_placeholder_text("Default model of the CLI" if agent in CLI_AGENTS else "")
        self.models_button.set_visible(agent not in CLI_AGENTS)
        self.ai_note.set_text(AGENT_NOTES[agent])
        self.ai_warning.set_markup(AGENT_WARNINGS.get(agent, ""))
        self.ai_warning.set_visible(agent in AGENT_WARNINGS)

    def _check_command(self) -> None:
        if self.checking:
            return
        agent, command = self.current_agent, self.command.get_text().strip()
        if not command:
            self.ai_note.set_text(f"Set the command of {AGENT_LABELS[agent]}.")
            return
        self.checking = True
        self.check_button.set_sensitive(False)
        self.ai_note.set_text(f"Checking {command}...")
        threading.Thread(target=self._check_worker, args=(agent, command), daemon=True).start()

    def _check_worker(self, agent: str, command: str) -> None:
        # Runs in a thread: no GTK calls here.
        try:
            text = f"Found {check_command(agent, command)}. {AGENT_NOTES[agent]}"
        except AgentError as exc:
            text = str(exc)
        GLib.idle_add(self._check_done, agent, text)

    def _check_done(self, agent: str, text: str) -> bool:
        self.checking = False
        self.check_button.set_sensitive(True)
        if agent == self.current_agent:
            self.ai_note.set_text(text)
        return False

    def _int_value(self, key: str, lower: int) -> int:
        try:
            return max(lower, int(self.data.get(key, EXAMPLE[key])))
        except (TypeError, ValueError):
            return max(lower, EXAMPLE[key])

    @staticmethod
    def _secret_entry(text: str) -> Gtk.Entry:
        entry = Gtk.Entry(hexpand=True)
        entry.set_visibility(False)
        entry.set_input_purpose(Gtk.InputPurpose.PASSWORD)
        entry.set_icon_from_icon_name(
            Gtk.EntryIconPosition.SECONDARY, "view-reveal-symbolic"
        )
        entry.set_icon_tooltip_text(Gtk.EntryIconPosition.SECONDARY, "Show or hide")
        entry.connect(
            "icon-press", lambda e, *_args: e.set_visibility(not e.get_visibility())
        )
        entry.set_text(text)
        return entry

    def _set_status(self, text: str) -> None:
        self.status.set_text(text)

    def _form_values(self) -> dict:
        values = {
            "url": self.url.get_text().strip().rstrip("/"),
            "user": self.user.get_text().strip(),
            "password": self.password.get_text(),
            "chemotion_token": self.chemotion_token.get_text().strip(),
            "verify_tls": self.verify_tls.get_active(),
            "hotkey": self.hotkey.get_text().strip(),
            "jupyter_url": self.jupyter_url.get_text().strip(),
            "jupyter_token": self.jupyter_token.get_text().strip(),
            "jupyter_password": self.jupyter_password.get_text(),
            "jupyter_folder": self.jupyter_folder.get_text().strip(),
            "jupyter_verify_tls": self.jupyter_verify_tls.get_active(),
            "developer_mode": self.developer_mode.get_active(),
            "github_token": self.github_token.get_text().strip(),
            "history_access": self.history_access.get_active(),
            "training_data": self.training_data.get_active(),
            "use_keyring": self.use_keyring.get_active(),
            "mcp_servers": [dict(spec) for spec in self.mcp_servers],
        }
        self._store_agent_fields()
        values.update(self.agent_values)
        values["agent"] = self.current_agent
        if values["jupyter_url"]:
            # A URL as Jupyter prints it carries the token: keep them apart.
            values["jupyter_url"], url_token = split_url(values["jupyter_url"])
            values["jupyter_token"] = values["jupyter_token"] or url_token
        values["jupyter_folder"] = jupyter_folder(values)
        for key, spin in self.spins.items():
            values[key] = spin.get_value_as_int()
        active = self.auto_run.get_active()
        values["auto_run"] = AUTO_RUN_MODES[active] if active in range(len(AUTO_RUN_MODES)) else "off"
        return values

    # --- MCP servers --------------------------------------------------------
    def _build_mcp_page(self, grid: Gtk.Grid) -> None:
        self.mcp_servers: list[dict] = mcp_servers(self.data)
        # The names this window knows (loaded, added, removed): a server the
        # assistant added meanwhile ("/mcp") is kept on Save (_merge_mcp_servers()).
        self.mcp_known = {spec["name"] for spec in self.mcp_servers}
        self.mcp_list = Gtk.ListBox(selection_mode=Gtk.SelectionMode.NONE)
        placeholder = Gtk.Label(label="No MCP servers yet.", margin=12)
        placeholder.get_style_context().add_class("dim-label")
        placeholder.show()
        self.mcp_list.set_placeholder(placeholder)
        scroller = Gtk.ScrolledWindow(hexpand=True, vexpand=True, min_content_height=180)
        scroller.set_policy(Gtk.PolicyType.NEVER, Gtk.PolicyType.AUTOMATIC)
        scroller.set_shadow_type(Gtk.ShadowType.IN)
        scroller.add(self.mcp_list)
        grid.attach(scroller, 0, 1, 2, 1)
        add_button = Gtk.Button(label="Add…")
        add_button.set_tooltip_text("Add a server: a program (command) or a URL")
        add_button.connect("clicked", lambda *_: self._edit_mcp_server(None))
        json_button = Gtk.Button(label="Add from JSON…")
        json_button.set_tooltip_text("Paste the JSON a server's README gives for Claude Desktop, Cursor or "
                                     "VS Code ({\"mcpServers\": {…}})")
        json_button.connect("clicked", lambda *_: self._add_mcp_json())
        buttons = Gtk.Box(spacing=8)
        buttons.pack_start(add_button, False, False, 0)
        buttons.pack_start(json_button, False, False, 0)
        grid.attach(buttons, 0, 2, 2, 1)
        self.mcp_note = Gtk.Label(
            label="Changes apply to the next conversation after Save. Values of environment variables and "
                  f"headers (e.g. API keys) are saved in {CONFIG_FILE} (readable only by you), not in the "
                  "keyring. Commands like npx or uvx download the server on its first start.",
            xalign=0, wrap=True, max_width_chars=60, selectable=True)
        self.mcp_note.get_style_context().add_class("dim-label")
        grid.attach(self.mcp_note, 0, 3, 2, 1)
        self._fill_mcp_list()

    def _fill_mcp_list(self) -> None:
        for child in self.mcp_list.get_children():
            self.mcp_list.remove(child)
        for spec in self.mcp_servers:
            row = Gtk.Box(spacing=10, margin=8)
            switch = Gtk.Switch(valign=Gtk.Align.CENTER, active=spec["enabled"])
            switch.set_tooltip_text("Off: kept in the settings, but not started")
            switch.connect("notify::active", lambda widget, _param, spec=spec: spec.update(enabled=widget.get_active()))
            row.pack_start(switch, False, False, 0)
            texts = Gtk.Box(orientation=Gtk.Orientation.VERTICAL, spacing=2)
            name = Gtk.Label(xalign=0)
            name.set_markup(f"<b>{GLib.markup_escape_text(spec['name'])}</b>")
            texts.pack_start(name, False, False, 0)
            detail = Gtk.Label(label=mcp_client.summary(spec), xalign=0, ellipsize=Pango.EllipsizeMode.END, max_width_chars=50)
            detail.set_tooltip_text(mcp_client.summary(spec))
            detail.get_style_context().add_class("dim-label")
            texts.pack_start(detail, False, False, 0)
            row.pack_start(texts, True, True, 0)
            edit = Gtk.Button(label="Edit…", valign=Gtk.Align.CENTER)
            edit.connect("clicked", lambda *_, spec=spec: self._edit_mcp_server(spec))
            remove = Gtk.Button.new_from_icon_name("user-trash-symbolic", Gtk.IconSize.BUTTON)
            remove.set_valign(Gtk.Align.CENTER)
            remove.set_tooltip_text("Remove this server")
            remove.connect("clicked", lambda *_, spec=spec: self._remove_mcp_server(spec))
            row.pack_end(remove, False, False, 0)
            row.pack_end(edit, False, False, 0)
            self.mcp_list.add(row)
        self.mcp_list.show_all()

    def _put_mcp_server(self, spec: dict, old_name: str | None = None) -> None:
        """Add `spec`, or replace the server named `old_name` (or `spec`'s name)."""
        names = {old_name, spec["name"]}
        self.mcp_known |= {spec["name"]}
        index = next((i for i, item in enumerate(self.mcp_servers) if item["name"] in names), None)
        self.mcp_servers = [item for item in self.mcp_servers if item["name"] not in names]
        self.mcp_servers.insert(len(self.mcp_servers) if index is None else index, spec)
        self._fill_mcp_list()

    def _merge_mcp_servers(self) -> None:
        """Keep the servers the assistant saved while this window was open."""
        added = [spec for spec in mcp_servers(read_raw_config(secrets=False)) if spec["name"] not in self.mcp_known]
        if added:
            self.mcp_servers += added
            self.mcp_known |= {spec["name"] for spec in added}
            self._fill_mcp_list()

    def _remove_mcp_server(self, spec: dict) -> None:
        self.mcp_servers = [item for item in self.mcp_servers if item is not spec]
        self._fill_mcp_list()
        self.mcp_note.set_text(f"Removed {spec['name']}. Save to apply.")

    def _add_mcp_json(self) -> None:
        dialog = Gtk.Dialog(title="Add MCP servers from JSON", transient_for=self, modal=True)
        dialog.add_button("Cancel", Gtk.ResponseType.CANCEL)
        dialog.add_button("Add", Gtk.ResponseType.OK).get_style_context().add_class("suggested-action")
        dialog.set_default_size(520, 360)
        box = dialog.get_content_area()
        box.set_spacing(8)
        box.set_border_width(12)
        hint = Gtk.Label(label="Paste the configuration from the server's documentation, e.g.\n"
                               '{"mcpServers": {"filesystem": {"command": "npx", "args": ["-y", '
                               '"@modelcontextprotocol/server-filesystem", "/home/me/Data"]}}}',
                         xalign=0, wrap=True, max_width_chars=70, selectable=True)
        hint.get_style_context().add_class("dim-label")
        box.pack_start(hint, False, False, 0)
        view = Gtk.TextView(monospace=True, wrap_mode=Gtk.WrapMode.WORD_CHAR, left_margin=6, top_margin=6)
        scroller = Gtk.ScrolledWindow(vexpand=True)
        scroller.set_shadow_type(Gtk.ShadowType.IN)
        scroller.add(view)
        box.pack_start(scroller, True, True, 0)
        error = Gtk.Label(xalign=0, wrap=True, max_width_chars=70, selectable=True)
        box.pack_start(error, False, False, 0)
        dialog.show_all()
        while dialog.run() == Gtk.ResponseType.OK:
            buffer = view.get_buffer()
            try:
                specs = mcp_client.parse_servers(buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False))
            except mcp_client.McpError as exc:
                error.set_text(str(exc))
                continue
            for spec in specs:
                self._put_mcp_server(spec)
            self.mcp_note.set_text(f"Added {', '.join(spec['name'] for spec in specs)}. Save to apply; "
                                   "Edit… → Test starts a server once.")
            break
        dialog.destroy()

    def _edit_mcp_server(self, spec: dict | None) -> None:
        """The add/edit dialog of one server (`spec` None: a new one)."""
        spec = spec or {"name": "", "command": "", "args": [], "env": {}, "url": "", "headers": {}, "enabled": True}
        dialog = Gtk.Dialog(title="MCP server", transient_for=self, modal=True)
        dialog.add_button("Cancel", Gtk.ResponseType.CANCEL)
        dialog.add_button("OK", Gtk.ResponseType.OK).get_style_context().add_class("suggested-action")
        dialog.set_default_size(540, -1)
        grid = Gtk.Grid(column_spacing=12, row_spacing=8, border_width=12)
        dialog.get_content_area().add(grid)

        def text_area(text: str, placeholder: str) -> tuple[Gtk.Widget, Gtk.TextView]:
            view = Gtk.TextView(monospace=True, left_margin=6, top_margin=4, bottom_margin=4)
            view.get_buffer().set_text(text)
            view.set_tooltip_text(placeholder)
            scroller = Gtk.ScrolledWindow(hexpand=True, min_content_height=70)
            scroller.set_shadow_type(Gtk.ShadowType.IN)
            scroller.add(view)
            return scroller, view

        def text_of(view: Gtk.TextView) -> str:
            buffer = view.get_buffer()
            return buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False)

        name = Gtk.Entry(hexpand=True, text=spec["name"], placeholder_text="e.g. filesystem")
        row = self._add_row(grid, 0, "Name", name)
        kind = Gtk.ComboBoxText()
        kind.append("stdio", "Program (command, stdio)")
        kind.append("http", "Remote server (URL, Streamable HTTP)")
        kind.set_active_id("http" if spec["url"] else "stdio")
        row = self._add_row(grid, row, "Type", kind)
        command = Gtk.Entry(hexpand=True, text=spec["command"], placeholder_text="e.g. npx, uvx, docker")
        args_box, args = text_area("\n".join(spec["args"]), "One argument per line, e.g.\n-y\n"
                                                           "@modelcontextprotocol/server-filesystem\n/home/me/Data")
        env_box, env = text_area("\n".join(f"{k}={v}" for k, v in spec["env"].items()), "NAME=value, one per line")
        url = Gtk.Entry(hexpand=True, text=spec["url"], placeholder_text="https://example.com/mcp")
        headers_box, headers = text_area("\n".join(f"{k}: {v}" for k, v in spec["headers"].items()),
                                         "Name: value, one per line, e.g. Authorization: Bearer …")
        rows = {}
        for key, text, widget in (("stdio", "Command", command), ("stdio", "Arguments\n(one per line)", args_box),
                                  ("stdio", "Environment\n(NAME=value)", env_box), ("http", "URL", url),
                                  ("http", "Headers\n(Name: value)", headers_box)):
            row = self._add_row(grid, row, text, widget)
            rows.setdefault(key, []).extend([grid.get_child_at(0, row - 1), widget])
        test = Gtk.Button(label="Test", halign=Gtk.Align.START)
        test.set_tooltip_text("Start the server, list its tools and end it again")
        grid.attach(test, 1, row, 1, 1)
        note = Gtk.Label(xalign=0, wrap=True, max_width_chars=60, selectable=True)
        note.get_style_context().add_class("dim-label")
        grid.attach(note, 0, row + 1, 2, 1)

        def show_kind(*_args) -> None:
            for key, widgets in rows.items():
                for widget in widgets:
                    widget.set_visible(key == kind.get_active_id())
            dialog.resize(dialog.get_size()[0], 1)

        def collect() -> dict | str:
            """The entry, or why it is not valid."""
            values = {"name": name.get_text().strip(), "enabled": spec.get("enabled", True)}
            if kind.get_active_id() == "http":
                values["url"] = url.get_text().strip()
                values["headers"] = {}
                for line in text_of(headers).splitlines():
                    key, colon, value = line.partition(":")
                    if line.strip() and not colon:
                        return f"“{line.strip()}” is no header: write Name: value."
                    if key.strip():
                        values["headers"][key.strip()] = value.strip()
            else:
                values["command"] = command.get_text().strip()
                values["args"] = [line.strip() for line in text_of(args).splitlines() if line.strip()]
                values["env"] = {}
                for line in text_of(env).splitlines():
                    key, equals, value = line.partition("=")
                    if line.strip() and not equals:
                        return f"“{line.strip()}” is no variable: write NAME=value."
                    if key.strip():
                        values["env"][key.strip()] = value.strip()
            problem = mcp_server_problem(values)
            if problem:
                return problem[0].upper() + problem[1:] + "."
            others = {item["name"] for item in self.mcp_servers if item is not spec and item["name"] != spec["name"]}
            if values["name"] in others:
                return f"There is already a server named {values['name']}."
            return normalize_mcp_server(values)

        def on_test(_button) -> None:
            values = collect()
            if isinstance(values, str):
                note.set_text(values)
                return
            test.set_sensitive(False)
            note.set_text(f"Starting {values['name']}… (a first start with npx or uvx downloads the server)")

            def worker() -> None:
                try:
                    text = "Works: " + mcp_client.test_server(values)
                except mcp_client.McpError as exc:
                    text = f"Did not start: {exc}"
                except Exception as exc:
                    text = f"Did not start: {type(exc).__name__}: {exc}"
                GLib.idle_add(show_test, text)

            def show_test(text: str) -> bool:
                if not closed:
                    test.set_sensitive(True)
                    note.set_text(text)
                return False

            threading.Thread(target=worker, daemon=True).start()

        closed = False
        kind.connect("changed", show_kind)
        test.connect("clicked", on_test)
        grid.show_all()
        show_kind()
        while dialog.run() == Gtk.ResponseType.OK:
            values = collect()
            if isinstance(values, str):
                note.set_text(values)
                continue
            self._put_mcp_server(values, spec["name"] or None)
            self.mcp_note.set_text(f"{values['name']}: changed. Save to apply.")
            break
        closed = True  # noqa: F841 (read by show_test)
        dialog.destroy()

    # --- AI models ----------------------------------------------------------
    def _load_models(self) -> None:
        if self.loading_models:
            return
        agent, fields = self.current_agent, self._agent_fields()
        if agent in CLI_AGENTS:
            return
        if not fields["url"]:
            self.ai_note.set_text("Set the API URL first.")
            return
        token = agent_token({AGENT_KEYS[agent].get("token", ""): fields["token"]}, agent)
        config = dataclasses.replace(Config("", "", ""), ai_url=fields["url"], ai_token=token)
        self.loading_models = True
        self.models_button.set_sensitive(False)
        self.ai_note.set_text("Loading models...")
        threading.Thread(target=self._models_worker, args=(agent, config), daemon=True).start()

    def _models_worker(self, agent: str, config: Config) -> None:
        # Runs in a thread: no GTK calls here.
        try:
            models, error = list_models(config), None
        except AgentError as exc:
            models, error = [], str(exc)
        GLib.idle_add(self._models_done, agent, models, error)

    def _models_done(self, agent: str, models: list[str], error: str | None) -> bool:
        self.loading_models = False
        self.models_button.set_sensitive(True)
        if agent != self.current_agent:
            return False  # switched to another agent meanwhile
        self.ai_model.set_models(models)
        if error:
            self.ai_note.set_text(f"{error}\nYou can still type a model id.")
        elif not models:
            self.ai_note.set_text("The API lists no models. You can still type a model id.")
        else:
            current = self.ai_model.get_text()
            known = "" if not current or current in models else f" “{current}” is not among them."
            self.ai_note.set_text(f"Connection OK: {len(models)} models.{known}")
        return False

    # --- JupyterLab -----------------------------------------------------------
    def _test_jupyter(self) -> None:
        if self.testing_jupyter:
            return
        values = self._form_values()
        if not values["jupyter_url"]:
            self.jupyter_note.set_text("Set the JupyterLab URL first.")
            return
        problem = jupyter_problem(values)
        if problem:
            self.jupyter_note.set_text(problem)
            return
        config = dataclasses.replace(
            Config("", "", ""), jupyter_url=values["jupyter_url"], jupyter_token=values["jupyter_token"],
            jupyter_password=values["jupyter_password"], jupyter_verify_tls=values["jupyter_verify_tls"],
        )
        self.testing_jupyter = True
        self.jupyter_test_button.set_sensitive(False)
        self.jupyter_note.set_text("Connecting...")
        threading.Thread(target=self._jupyter_worker, args=(config,), daemon=True).start()

    def _jupyter_worker(self, config: Config) -> None:
        # Runs in a thread: no GTK calls here.
        try:
            text = JupyterClient(config).test()
        except JupyterError as exc:
            text = str(exc)
        except Exception as exc:
            text = f"Connection failed: {exc}"
        GLib.idle_add(self._jupyter_done, text)

    def _jupyter_done(self, text: str) -> bool:
        self.testing_jupyter = False
        self.jupyter_test_button.set_sensitive(True)
        self.jupyter_note.set_text(text)
        return False

    # --- chemotion_api version ----------------------------------------------
    def _api_tags_worker(self) -> None:
        try:
            (tags, branches), error = api_versions.list_refs(), ""
        except api_versions.VersionError as exc:
            tags, branches, error = [], [], str(exc)
        GLib.idle_add(self._api_tags_done, tags, branches, error)

    def _api_tags_done(self, tags: list[str], branches: list[str], error: str) -> bool:
        self.api_busy = False
        self.api_tags, self.api_branches, self.api_error = tags, branches, error
        self._fill_api_versions()
        return False

    def _release(self, eln: str) -> "api_versions.Release | None":
        """The release for ELN version `eln`, None without tags or a line."""
        try:
            return api_versions.release_for(eln, self.api_tags) if self.api_tags else None
        except api_versions.VersionError:
            return None

    def _fill_api_versions(self) -> None:
        """Developer mode: the released tags and the branches (id "branch:<name>"). Else the ELN
        versions with a release (id = ELN version)."""
        self.api_filling = True
        try:
            self.api_version.remove_all()
            tag, branch = api_versions.installed_tag(), api_versions.installed_branch()
            tags = self.api_tags
            if self.developer_mode.get_active():
                branches = self.api_branches
                for name in tags:
                    self.api_version.append(name, f"{name} (installed)" if name == tag else name)
                for name in branches:
                    self.api_version.append(f"branch:{name}",
                                            f"branch {name}" + (" (installed)" if name == branch else ""))
                active = self.api_choice if self.api_choice in tags or str(self.api_choice).startswith("branch:") \
                    else f"branch:{branch}" if branch in branches else tag if tag in tags else \
                    (tags[0] if tags else None)
            else:
                ids = api_versions.eln_versions(tags)
                for eln in ids:
                    release = self._release(eln)
                    if release is None:
                        continue
                    mark = " (installed)" if release.tag == tag and not branch else ""
                    self.api_version.append(eln, f"{eln} → chemotionapi {release.tag}{mark}")
                detected = self._release(self.eln_detected) if self.eln_detected else None
                installed_eln = api_versions.eln_of(tag) if tag and not branch else ""
                active = next((choice for choice in (self.api_choice, detected.eln if detected else None,
                                                     installed_eln, ids[0] if ids else None)
                               if choice in ids), None)
            self.api_version.set_active_id(active)
            self.api_row_label.set_text("chemotion_api version" if self.developer_mode.get_active()
                                        else "Chemotion version")
        finally:
            self.api_filling = False
        self._update_api_button()
        self._update_api_note()

    def _on_api_choice(self, _combo: Gtk.ComboBoxText) -> None:
        if not self.api_filling:
            self.api_choice = self.api_version.get_active_id()
            self.api_install_text = ""  # the last install's message belongs to the old choice
        self._update_api_button()
        self._update_api_note()

    def _selected_ref(self) -> str:
        """What Install installs: a tag, "branch:<name>" or "" (nothing chosen)."""
        chosen = self.api_version.get_active_id()
        if not chosen or self.developer_mode.get_active() or chosen.startswith("branch:"):
            return chosen or ""
        release = self._release(chosen)
        return release.tag if release else ""

    def _update_api_button(self) -> None:
        if WINDOWS:
            return
        ref = self._selected_ref()
        if ref.startswith("branch:"):
            current = api_versions.installed_branch() == ref.removeprefix("branch:")
        else:
            current = ref == api_versions.installed_tag() and not api_versions.installed_branch()
        self.api_install_button.set_sensitive(not self.api_busy and bool(ref) and not current)
        self.api_install_button.set_label("Installed" if ref and current else "Install")

    def _update_api_note(self) -> None:
        installed = api_versions.installed_label() or "unknown"
        tag = api_versions.installed_tag()
        lines = []
        if self.api_install_text:
            lines.append(self.api_install_text)
        elif tag and not api_versions.installed_branch() and api_versions.eln_of(tag):
            lines.append(f"Installed: chemotionapi {tag} (for ELN {api_versions.eln_of(tag)}).")
        else:
            lines.append(f"Installed: {installed}.")
        if self.eln_detected:
            line = f"Your Chemotion ({self.eln_url}) runs ELN {self.eln_detected}."
            release = self._release(self.eln_detected)
            if release is not None and not release.exact:
                line += (f" There is no release for it yet, the nearest lower one is for ELN {release.eln}.")
            lines.append(line)
            warning = ""
            if not api_versions.installed_branch():
                try:
                    warning = api_versions.check_installed(self.eln_detected, self.api_tags or None, tag)
                except api_versions.VersionError:
                    warning = ""
            if warning:
                warning = warning.replace(" (Settings \u2192 Chemotion)", "")  # we are there
                lines.append(warning + (" This build ships one release; builds for other versions come later."
                                        if WINDOWS else ""))
        elif self.eln_error:
            lines.append(f"Could not read the Chemotion version: {self.eln_error}")
        if not WINDOWS:
            if self.api_busy:
                lines.append("Loading the released versions...")
            elif self.api_error:
                lines.append(f"Cannot list the released versions: {self.api_error}")
            elif not self.api_tags:
                lines.append("No released version found.")
            elif self.developer_mode.get_active():
                count = len(self.api_branches)
                more = f" and {count} branch{'' if count == 1 else 'es'}" if count else ""
                lines.append(f"{len(self.api_tags)} released version{'' if len(self.api_tags) == 1 else 's'}{more}.")
        self.api_note.set_text("\n".join(lines))

    def _schedule_detect(self) -> None:
        """The URL field changed: detect the ELN version once typing paused."""
        if self.detect_timer:
            GLib.source_remove(self.detect_timer)
        self.detect_timer = GLib.timeout_add(DETECT_DELAY_MS, self._detect_timeout)

    def _detect_timeout(self) -> bool:
        self.detect_timer = 0
        self._detect_eln()
        return False

    def _detect_eln(self) -> None:
        """Read the server's ELN version in a thread (a stale answer is dropped)."""
        url = self.url.get_text().strip().rstrip("/")
        self.detect_request += 1
        request, verify = self.detect_request, self.verify_tls.get_active()
        if not url.lower().startswith(("http://", "https://")) or " " in url:
            self.eln_detected, self.eln_error, self.eln_url = "", "", ""
            self._after_detect()
            return

        def worker() -> None:
            try:
                version, error = api_versions.server_eln_version(url, verify), ""
            except api_versions.VersionError as exc:
                version, error = "", str(exc)
            GLib.idle_add(self._detect_done, request, url, version, error)

        threading.Thread(target=worker, name="eln-version", daemon=True).start()

    def _detect_done(self, request: int, url: str, version: str, error: str) -> bool:
        if request == self.detect_request:  # not the answer to an earlier URL
            self.eln_detected, self.eln_error, self.eln_url = version, error, url
            if version:
                self.api_choice = None  # the detected version is preselected again
            self._after_detect()
        return False

    def _after_detect(self) -> None:
        if WINDOWS:
            self._update_api_note()
        elif not self.api_busy:
            self._fill_api_versions()
        else:
            self._update_api_note()  # the list is not there yet; it applies the detection

    def _on_install_api(self, _button: Gtk.Button) -> None:
        ref = self._selected_ref()
        if self.api_busy or not ref:
            return
        self.api_busy = True
        self._update_api_button()
        self.api_version.set_sensitive(False)
        self.developer_mode.set_sensitive(False)  # it refills the list
        label = f"branch {ref.removeprefix('branch:')}" if ref.startswith("branch:") else ref
        self.api_install_text = f"Installing chemotion_api {label}, this takes a minute..."
        self._update_api_note()
        threading.Thread(target=self._install_api_worker, args=(ref, label), daemon=True).start()

    def _install_api_worker(self, ref: str, label: str) -> None:
        # Runs in a thread: no GTK calls here.
        _ok, text = api_versions.install(ref)
        GLib.idle_add(self._install_api_done, text)

    def _install_api_done(self, text: str) -> bool:
        self.api_version.set_sensitive(True)
        self.developer_mode.set_sensitive(True)
        self.api_install_text = text
        self._api_tags_done(self.api_tags, self.api_branches, self.api_error)  # moves "(installed)"
        return False

    # --- Test connection ----------------------------------------------------
    def _on_test(self, _button: Gtk.Button) -> None:
        values = self._form_values()
        if self.testing:
            return
        problem = config_problem(values)
        if problem:
            self._set_status(problem)
            return
        password = os.environ.get("CHEMOTION_PASSWORD") or values["password"]
        self.testing = True
        self.test_button.set_sensitive(False)
        self._set_status("Connecting...")
        threading.Thread(
            target=self._test_worker,
            args=(values["url"], values["user"], password, values["chemotion_token"], values["verify_tls"]),
            daemon=True,
        ).start()

    def _test_worker(self, url: str, user: str, password: str, token: str, verify_tls: bool) -> None:
        # Runs in a thread: no GTK calls here.
        try:
            from chemotion_api import Instance
            from chemotion_runner import login

            instance = Instance(url, verify_ssl=verify_tls)
            login(instance.test_connection(), user, password, token)
            count = len(instance.get_root_collection().children)
            who = "with the API token" if token and getattr(instance._con, "_bearer_token", None) == token else f"as {user}"
            text = f"Connection OK: logged in {who}, {count} top-level collection{'' if count == 1 else 's'}."
        except PermissionError:
            text = "Connection OK, but the login failed: check the API token or user and password."
        except Exception as exc:
            text = f"Connection failed: {exc}"
        GLib.idle_add(self._test_done, text)

    def _test_done(self, text: str) -> bool:
        self.testing = False
        self.test_button.set_sensitive(True)
        self._set_status(text)
        if text.startswith("Connection OK"):
            self._detect_eln()
        return False

    def _update_secret_note(self) -> None:
        # storage_location() may look for the keyring first (D-Bus, up to
        # keystore.PROBE_TIMEOUT_S): not on the main loop.
        self.note_request += 1
        request, use_keyring = self.note_request, self.use_keyring.get_active()
        self.secret_note.set_text("Passwords and tokens are saved in: …")

        def worker() -> None:
            GLib.idle_add(self._show_secret_note, request, storage_location(use_keyring))

        threading.Thread(target=worker, name="storage-location", daemon=True).start()

    def _show_secret_note(self, request: int, storage: str) -> bool:
        if request == self.note_request:  # not the answer to an earlier toggle
            self.secret_note.set_text(f"Passwords and tokens are saved in: {storage}")
        return False

    def _recover_secrets(self) -> bool:
        """Read the keyring again after it failed when the window opened: the
        secret fields were empty then, and saving them would delete the
        secrets. Fills the fields that are still empty; False if it fails again."""
        data = read_raw_config(retry=True)
        if data.keyring_problem:
            self._set_status(f"Not saved: the passwords and tokens in the system keyring cannot be read "
                             f"({data.keyring_problem}), and saving would delete them.")
            return False
        for key, entry in self.secret_entries.items():
            if not entry.get_text():
                entry.set_text(str(data.get(key) or ""))
        self._store_agent_fields()
        for key, agent in self.token_keys.items():
            if not self.agent_values.get(key):
                self.agent_values[key] = str(data.get(key) or "")
                if agent == self.current_agent:
                    self.ai_token.set_text(self.agent_values[key])
        self.keyring_failed = False
        return True

    def _on_save(self, _button: Gtk.Button) -> None:
        if self.saving:
            return
        if self.keyring_failed and not self._recover_secrets():
            return
        self._merge_mcp_servers()
        values = self._form_values()
        if values["hotkey"] and not Gtk.accelerator_parse(values["hotkey"])[0]:
            self._set_status(f"“{values['hotkey']}” is not a key: write it like <Control>space or <Super>c.")
            return
        # Update the dict that was read, so keys unknown to this form are kept.
        self.data.update(values)
        self.jupyter_url.set_text(values["jupyter_url"])
        self.jupyter_token.set_text(values["jupyter_token"])
        # Storing in the keyring may wait for an unlock prompt, or for another
        # program's save: not on the main loop. Not a daemon thread: a save
        # finishes after the window was closed.
        self.saving = True
        self.save_button.set_sensitive(False)
        self._set_status("Saving...")
        threading.Thread(target=self._save_worker, args=(dict(self.data), values), name="save").start()

    def _save_worker(self, data: dict, values: dict) -> None:
        # Runs in a thread: no GTK calls here.
        try:
            save_raw_config(data)
        except OSError as exc:
            error = f"Could not save: {exc}"
        else:
            error = None
        GLib.idle_add(self._save_done, values, error)

    def _save_done(self, values: dict, error: str | None) -> bool:
        self.saving = False
        self.save_button.set_sensitive(True)
        if error:
            self._set_status(error)
            return False
        problem = (self._save_lessons() or config_problem(values) or ai_problem(values)
                   or jupyter_problem(values))
        if not WINDOWS:
            # The GNOME shortcut is the hotkey; the app needs no restart.
            try:
                problem = hotkey.register_gnome(values["hotkey"]) or problem
            except Exception as exc:
                problem = f"Could not set the GNOME shortcut: {exc}"
        # The app reads the config at the start of every conversation.
        self._set_status(f"Saved. {problem or 'Applies to the next conversation.'}")
        return False

    # --- History ------------------------------------------------------------
    def _update_history_note(self) -> None:
        count = history.count()
        self.history_note.set_text(f"{count} saved conversation{'' if count == 1 else 's'}")
        self.clear_history_button.set_sensitive(count > 0)

    def _on_clear_history(self, _button: Gtk.Button) -> None:
        dialog = Gtk.MessageDialog(
            transient_for=self, modal=True, message_type=Gtk.MessageType.QUESTION,
            buttons=Gtk.ButtonsType.NONE, text="Delete all saved conversations?",
        )
        dialog.format_secondary_text("They can no longer be continued from the prompt. "
                                     "A conversation that is open right now is saved again when it goes on.")
        dialog.add_button("Cancel", Gtk.ResponseType.CANCEL)
        dialog.add_button("Delete", Gtk.ResponseType.ACCEPT).get_style_context().add_class("destructive-action")
        answer = dialog.run()
        dialog.destroy()
        if answer != Gtk.ResponseType.ACCEPT:
            return
        try:
            deleted = history.clear()
        except OSError as exc:
            self._set_status(f"Could not clear the history: {exc}")
        else:
            self._set_status(f"Deleted {deleted} conversation{'' if deleted == 1 else 's'}.")
        self._update_history_note()

    def _update_training_note(self, text: str = "") -> None:
        count = training.count()
        self.training_note.set_text(text or f"{count} conversation{'' if count == 1 else 's'} recorded")
        self.delete_training_button.set_sensitive(count > 0)

    def _redact_values(self) -> list[str]:
        """The secrets as the form holds them (they must not appear in an export)."""
        self._store_agent_fields()
        values = [entry.get_text() for entry in self.secret_entries.values()]
        values += [str(self.agent_values.get(key) or "") for key in self.token_keys]
        return [value for value in values if value]

    def _on_export_training(self, _button: Gtk.Button) -> None:
        chooser = Gtk.FileChooserNative.new("Export training data to…", self, Gtk.FileChooserAction.SELECT_FOLDER,
                                            "Export", "Cancel")
        if chooser.run() != Gtk.ResponseType.ACCEPT:
            return
        folder = chooser.get_filename()
        if not folder:
            return
        private = {"url": self.url.get_text().strip(), "user": self.user.get_text().strip()}
        redact = self._redact_values()
        self.export_button.set_sensitive(False)
        self._update_training_note("Exporting…")

        def worker() -> None:
            try:
                text = training.export(Path(folder), private=private, redact=redact).text()
            except Exception as exc:  # noqa: BLE001 - shown to the user
                text = f"Export failed: {exc}"
            GLib.idle_add(self._export_done, text)

        threading.Thread(target=worker, name="training-export", daemon=True).start()

    def _export_done(self, text: str) -> bool:
        self.export_button.set_sensitive(True)
        self._update_training_note(text)
        return False

    def _on_delete_training(self, _button: Gtk.Button) -> None:
        dialog = Gtk.MessageDialog(
            transient_for=self, modal=True, message_type=Gtk.MessageType.QUESTION,
            buttons=Gtk.ButtonsType.NONE, text="Delete all recorded training data?",
        )
        dialog.format_secondary_text("The recorded conversations in the training folder are deleted. "
                                     "Exports you made earlier stay where you put them.")
        dialog.add_button("Cancel", Gtk.ResponseType.CANCEL)
        dialog.add_button("Delete", Gtk.ResponseType.ACCEPT).get_style_context().add_class("destructive-action")
        answer = dialog.run()
        dialog.destroy()
        if answer != Gtk.ResponseType.ACCEPT:
            return
        try:
            deleted = training.clear()
        except OSError as exc:
            self._set_status(f"Could not delete the training data: {exc}")
        else:
            self._set_status(f"Deleted {deleted} recorded conversation{'' if deleted == 1 else 's'}.")
        self._update_training_note()

    def _save_lessons(self) -> str | None:
        """Write the edited lessons; a problem, or None."""
        buffer = self.lessons_view.get_buffer()
        text = buffer.get_text(buffer.get_start_iter(), buffer.get_end_iter(), False)
        if text == self.lessons_text:
            return None
        if lessons.read_text() != self.lessons_text:
            return ("The lessons were not saved: the assistant changed them meanwhile. "
                    "Close and open the settings again to edit them.")
        try:
            lessons.write_text(text)
        except OSError as exc:
            return f"Could not save the lessons: {exc}"
        self.lessons_text = lessons.read_text()
        buffer.set_text(self.lessons_text)
        return None

    def _on_clear_lessons(self, _button: Gtk.Button) -> None:
        dialog = Gtk.MessageDialog(
            transient_for=self, modal=True, message_type=Gtk.MessageType.QUESTION,
            buttons=Gtk.ButtonsType.NONE, text="Delete all lessons?",
        )
        dialog.format_secondary_text("New conversations start without them.")
        dialog.add_button("Cancel", Gtk.ResponseType.CANCEL)
        dialog.add_button("Delete", Gtk.ResponseType.ACCEPT).get_style_context().add_class("destructive-action")
        answer = dialog.run()
        dialog.destroy()
        if answer != Gtk.ResponseType.ACCEPT:
            return
        try:
            lessons.write_text("")
        except OSError as exc:
            self._set_status(f"Could not clear the lessons: {exc}")
            return
        self.lessons_text = ""
        self.lessons_view.get_buffer().set_text("")
        self._set_status("Deleted the lessons.")

    # --- Service ------------------------------------------------------------
    def _update_service_button(self) -> None:
        label = "Stop app" if app_control.is_running() else "Start app"
        self.service_button.set_label(label)

    def _on_service_toggle(self, _button: Gtk.Button) -> None:
        stop = app_control.is_running()
        try:
            app_control.stop() if stop else app_control.start()
        except app_control.ControlError as exc:
            self._set_status(f"Could not {'stop' if stop else 'start'} the app: {exc}")
        else:
            self._set_status("App stopped (it starts again at next login)." if stop else "App started.")
        self._update_service_button()


def main() -> None:
    # Matches the .desktop file name so the desktop shows its name and icon.
    GLib.set_prgname(PRGNAME)
    # A locked keyring must not keep the window from opening.
    limit_main_thread_wait(MAIN_THREAD_KEYRING_WAIT_S)
    window = SettingsWindow()
    window.show_all()
    Gtk.main()


if __name__ == "__main__":
    main()
