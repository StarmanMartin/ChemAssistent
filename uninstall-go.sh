#!/usr/bin/env bash
# Remove the Go version of ChemAssistent (opt-in installer's counterpart). Keeps the config, history,
# lessons and the keyring entries, and does not touch the Python app (~/.local/share/chem-assistent):
# the service, menu entries and icon are removed only while they belong to the Go app.
set -euo pipefail

APP_DIR="$HOME/.local/share/chem-assistent-go"
DATA_DIR="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
UNIT="$CONFIG_HOME/systemd/user/chem-assistent.service"
have_systemd=0
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  have_systemd=1
fi

# Only the Go app's own entries (they name its folder); after install.sh they are the Python app's.
if [[ -f "$UNIT" ]] && grep -q 'chem-assistent-go' "$UNIT"; then
  if ((have_systemd)); then systemctl --user disable --now chem-assistent.service 2>/dev/null || true; fi
  # The global hotkey is a GNOME custom shortcut that runs this program.
  if [[ -x "$APP_DIR/chem-assistent" ]]; then "$APP_DIR/chem-assistent" hotkey --unregister 2>/dev/null || true; fi
  rm -f "$UNIT"
  if ((have_systemd)); then systemctl --user daemon-reload; fi
fi
for desktop in chem-assistent.desktop chem-assistent-settings.desktop; do
  file="$DATA_DIR/applications/$desktop"
  if [[ -f "$file" ]] && grep -q 'chem-assistent-go' "$file"; then
    rm -f "$file"
    rm -f "$DATA_DIR/icons/hicolor/scalable/apps/chem-assistent.svg"
  fi
done
rm -rf "$APP_DIR" "$APP_DIR.new" "$APP_DIR.old"

echo "Application removed."
echo "Configuration was kept at:"
echo "  $CONFIG_HOME/chem-assistent"
echo "  and its passwords and tokens in the system keyring (entries \"ChemAssistent: ...\", e.g. in Seahorse)"
echo "State (history, lessons, jobs):"
echo "  ${XDG_STATE_HOME:-$HOME/.local/state}/chem-assistent"
echo "The Python app, if installed, is untouched; run install.sh to start it again."
