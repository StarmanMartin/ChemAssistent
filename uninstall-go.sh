#!/usr/bin/env bash
# Kept for old links: uninstall.sh removes the app now. Same arguments.
set -euo pipefail
# Only next to a real file: through a pipe (curl | bash) there is none, and "$0" would be "bash",
# i.e. an uninstall.sh in the current directory.
here=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
  here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi
if [[ -n "$here" && -f "$here/uninstall.sh" ]]; then exec bash "$here/uninstall.sh" "$@"; fi
repo="${CHEM_ASSISTENT_REPO:-StarmanMartin/ChemAssistent}"; repo="${repo%/}"; repo="${repo%.git}"; repo="${repo#https://github.com/}"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://raw.githubusercontent.com/$repo/${CHEM_ASSISTENT_REF:-main}/uninstall.sh" -o "$tmp/uninstall.sh"
bash "$tmp/uninstall.sh" "$@"
