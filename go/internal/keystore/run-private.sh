#!/bin/sh
# Runs the keystore tests that write into a real Secret Service inside a
# PRIVATE session bus with its own gnome-keyring-daemon, so nothing here can
# touch the user's real keyring or session bus. Adapted from the G0
# spike's backends/keyring/run-private.sh (removed; see git history).
#   run-private.sh [test]      go test ./internal/keystore/... (verbose)
#   run-private.sh compat      Python keystore.py (CHEM_ASSISTENT_PYTHON, run in CHEM_ASSISTENT_REPO) <-> Go round trip
# Needs gnome-keyring-daemon and dbus-run-session. DISPLAY/WAYLAND_DISPLAY are
# unset: an unlock prompt then fails at once, like a dismissed one.
set -eu
mode=${1:-test}
here=$(cd "$(dirname "$0")" && pwd)
gomod=$(cd "$here/../.." && pwd)                       # .../go
repo=${CHEM_ASSISTENT_REPO:-$(cd "$gomod/.." && pwd)}  # the tree whose keystore.py is used (compat)
python=${CHEM_ASSISTENT_PYTHON:-/home/martin/Deveolop/KIT/ChemAssistent/.venv/bin/python}
tmp=$(mktemp -d "/tmp/kr-XXXXXX")   # short: AF_UNIX paths are limited to ~100 bytes
mkdir -p "$tmp/data" "$tmp/run"
chmod 700 "$tmp/run"
export XDG_DATA_HOME="$tmp/data" XDG_RUNTIME_DIR="$tmp/run"
unset DISPLAY WAYLAND_DISPLAY
export CHEM_MODE="$mode" CHEM_GOMOD="$gomod" CHEM_REPO="$repo" CHEM_PY="$python" CHEM_TMP="$tmp"
trap 'rm -rf "$tmp"' EXIT
dbus-run-session -- sh -c '
  set -eu
  case "$DBUS_SESSION_BUS_ADDRESS" in
    *"/tmp/dbus-"*) ;;
    *) echo "not a private bus: $DBUS_SESSION_BUS_ADDRESS" >&2; exit 3 ;;
  esac
  export CHEMASSISTENT_PRIVATE_BUS=1
  echo -n pw | gnome-keyring-daemon --login --foreground --components=secrets >"$CHEM_TMP/gkd.log" 2>&1 &
  gkd=$!
  trap "kill $gkd 2>/dev/null || true" EXIT
  sleep 1   # the daemon needs a moment to own org.freedesktop.secrets
  export PATH="$PATH:/usr/local/go/bin"
  cd "$CHEM_GOMOD"
  case "$CHEM_MODE" in
    test)   go test -count=1 -v ./internal/keystore/... ;;
    compat)
      export CHEM_COMPAT=1
      py() { (cd "$CHEM_REPO" && "$CHEM_PY" -c "$1"); }
      echo "== Go writes"
      go test -count=1 -run PrivateBusCompatGoWrite ./internal/keystore/...
      echo "== Python reads what Go wrote, then writes"
      py "import keystore; print(keystore.read_all([\"password\", \"gemini_token\"])); assert keystore.read(\"password\") == \"from-go ä ✓\"; keystore.write(\"password\", \"from-python ä\", \"x\"); keystore.write(\"ai_token\", \"py-token\", \"x\")"
      echo "== Go reads what Python wrote"
      CHEM_COMPAT_STEP=after-python-write go test -count=1 -run PrivateBusCompatGoRead ./internal/keystore/...
      echo "== Python deletes, Go sees it gone"
      py "import keystore; keystore.delete(\"ai_token\")"
      CHEM_COMPAT_STEP=after-python-delete go test -count=1 -run PrivateBusCompatGoRead ./internal/keystore/...
      echo "== compat OK" ;;
  esac
'
