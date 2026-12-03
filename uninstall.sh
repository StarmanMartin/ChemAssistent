#!/usr/bin/env bash
# Remove ChemAssistent (the Go version, and a leftover Python version's folder). Keeps the config,
# history, lessons and the keyring entries.
set -euo pipefail

APP_DIR="$HOME/.local/share/chem-assistent-go"
PYTHON_APP_DIR="$HOME/.local/share/chem-assistent"
DATA_DIR="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
UNIT="$CONFIG_HOME/systemd/user/chem-assistent.service"
have_systemd=0
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  have_systemd=1
fi

# The service, the menu entries and the icon (they belong to whichever version was installed last).
if ((have_systemd)); then systemctl --user disable --now chem-assistent.service 2>/dev/null || true; fi
# The global hotkey is a GNOME custom shortcut that runs the app's hotkey command.
if [[ -x "$APP_DIR/chem-assistent" ]]; then "$APP_DIR/chem-assistent" hotkey --unregister 2>/dev/null || true; fi
if [[ -x "$PYTHON_APP_DIR/.venv/bin/python" && -f "$PYTHON_APP_DIR/hotkey.py" ]]; then
  "$PYTHON_APP_DIR/.venv/bin/python" "$PYTHON_APP_DIR/hotkey.py" --unregister 2>/dev/null || true
fi
rm -f "$UNIT"
if ((have_systemd)); then systemctl --user daemon-reload; fi
rm -f "$DATA_DIR/applications/chem-assistent.desktop" "$DATA_DIR/applications/chem-assistent-settings.desktop"
rm -f "$DATA_DIR/icons/hicolor/scalable/apps/chem-assistent.svg"
# The application folders (a Python version's one only when it is the old app: it has app.py or a venv).
rm -rf "$APP_DIR" "$APP_DIR.new" "$APP_DIR.old"
if [[ -f "$PYTHON_APP_DIR/app.py" || -d "$PYTHON_APP_DIR/.venv" ]]; then rm -rf "$PYTHON_APP_DIR"; fi

echo "Application removed."
echo "Configuration was kept at:"
echo "  $CONFIG_HOME/chem-assistent"
echo "  and its passwords and tokens in the system keyring (entries \"ChemAssistent: ...\", e.g. in Seahorse)"
echo "State (history, lessons, jobs):"
echo "  ${XDG_STATE_HOME:-$HOME/.local/state}/chem-assistent"
