#!/usr/bin/env bash
# Write License.md into the bundle made by build.sh; fails when any license information is missing
# (see go/cmd/licenses). Run in MSYS2 UCRT64 like build.sh:
#
#   go/build/windows/licenses.sh <out-dir>
set -euo pipefail
OUT="$(cygpath -u "${1:?usage: licenses.sh <out-dir>}")"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../../.." && pwd)"
B="$OUT/ChemAssistentGo"
LIC="$OUT/licenses-input"
cd "$REPO/go"
go run ./cmd/licenses \
  -bundle "$(cygpath -m "$B")" -input "$(cygpath -m "$LIC")" \
  -exe "$(cygpath -m "$B/ChemAssistentGo.exe"),$(cygpath -m "$B/chem-assistent-console.exe"),$(cygpath -m "$B/chem-assistent-headless.exe")" \
  -modcache "$(go env GOMODCACHE)" -goroot "$(go env GOROOT)" \
  -app-license "$(cygpath -m "$REPO/LICENSE")"
