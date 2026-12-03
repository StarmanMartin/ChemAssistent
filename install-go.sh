#!/usr/bin/env bash
# Kept for old links: the Go version is the product now, install.sh installs it. Same arguments.
#   curl -fsSL https://raw.githubusercontent.com/StarmanMartin/ChemAssistent/main/install-go.sh | bash
set -euo pipefail
# Only next to a real file: through a pipe (curl | bash) there is none, and "$0" would be "bash",
# i.e. an install.sh in the current directory.
here=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
  here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi
if [[ -n "$here" && -f "$here/install.sh" ]]; then exec bash "$here/install.sh" "$@"; fi
repo="${CHEM_ASSISTENT_REPO:-StarmanMartin/ChemAssistent}"; repo="${repo%/}"; repo="${repo%.git}"; repo="${repo#https://github.com/}"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
curl -fsSL "https://raw.githubusercontent.com/$repo/${CHEM_ASSISTENT_REF:-main}/install.sh" -o "$tmp/install.sh"
bash "$tmp/install.sh" "$@"
