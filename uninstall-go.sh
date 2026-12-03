#!/usr/bin/env bash
# Kept for old links: uninstall.sh removes the app now. Same arguments.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd || true)"
if [[ -n "$here" && -f "$here/uninstall.sh" ]]; then exec bash "$here/uninstall.sh" "$@"; fi
repo="${CHEM_ASSISTENT_REPO:-StarmanMartin/ChemAssistent}"; repo="${repo%/}"; repo="${repo%.git}"; repo="${repo#https://github.com/}"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://raw.githubusercontent.com/$repo/${CHEM_ASSISTENT_REF:-main}/uninstall.sh" -o "$tmp/uninstall.sh"
bash "$tmp/uninstall.sh" "$@"
