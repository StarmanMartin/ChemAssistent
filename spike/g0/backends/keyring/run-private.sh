#!/bin/sh
# Runs a command inside a PRIVATE session bus with its own gnome-keyring-daemon,
# so nothing here can touch the user's real keyring or session bus.
#   run-private.sh test     go test ./keyring/... (verbose)
#   run-private.sh demo     write / read_all / delete / locked demo
#   run-private.sh compat   Python keystore.py <-> Go compatibility
#   run-private.sh nokeyring   Open() on a bus without a Secret Service
# Needs gnome-keyring-daemon and dbus-run-session. DISPLAY/WAYLAND_DISPLAY are
# unset: an unlock prompt then fails at once, like a dismissed one.
set -eu
mode=${1:-test}
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
repo=${CHEM_ASSISTENT_REPO:-/home/martin/Deveolop/KIT/ChemAssistent}
tmp=$(mktemp -d "/tmp/kr-XXXXXX")   # short: AF_UNIX paths are limited to ~100 bytes
mkdir -p "$tmp/data" "$tmp/run"
chmod 700 "$tmp/run"
export XDG_DATA_HOME="$tmp/data" XDG_RUNTIME_DIR="$tmp/run" HOME_REAL="$HOME"
unset DISPLAY WAYLAND_DISPLAY
export CHEM_MODE="$mode" CHEM_ROOT="$root" CHEM_REPO="$repo" CHEM_TMP="$tmp"
trap '[ -n "${KEEP_LOG:-}" ] && cp "$tmp/gkd.log" "$KEEP_LOG" 2>/dev/null; rm -rf "$tmp"' EXIT
dbus-run-session -- sh -c '
  set -eu
  case "$DBUS_SESSION_BUS_ADDRESS" in
    *"/tmp/dbus-"*) ;;
    *) echo "not a private bus: $DBUS_SESSION_BUS_ADDRESS" >&2; exit 3 ;;
  esac
  export CHEMASSISTENT_PRIVATE_BUS=1
  if [ "$CHEM_MODE" != nokeyring ]; then
    echo -n pw | gnome-keyring-daemon --login --foreground --components=secrets >"$CHEM_TMP/gkd.log" 2>&1 &
    gkd=$!
    trap "kill $gkd 2>/dev/null || true" EXIT
    sleep 1   # the daemon needs a moment to own org.freedesktop.secrets
  fi
  export PATH="$PATH:/usr/local/go/bin"
  cd "$CHEM_ROOT"
  go build -o "$CHEM_TMP/kd" ./cmd/keyring-demo
  kd="$CHEM_TMP/kd"
  case "$CHEM_MODE" in
    test)  go test -count=1 -v ./keyring/... ;;
    nokeyring) "$kd" open || true ;;
    demo)
      "$kd" open
      "$kd" write password "s3cret-pw"
      "$kd" write ai_token "tok-ä-日本"
      "$kd" readall password ai_token jupyter_token
      "$kd" write ai_token "tok-2"
      "$kd" read ai_token
      "$kd" delete ai_token
      "$kd" readall password ai_token
      echo "--- locking the default keyring (no display: the unlock prompt cannot open)"
      "$kd" lock
      "$kd" readall password || true
      "$kd" write password "new" || true
      ;;
    compat)
      py="$CHEM_REPO/.venv/bin/python"
      pyk() { (cd "$CHEM_REPO" && "$py" -c "import sys, keystore; a=sys.argv; r=getattr(keystore, a[1])(*a[2:]); print(r if r is not None else \"\")" "$@"); }
      echo "== Python writes, Go reads"
      (cd "$CHEM_REPO" && "$py" -c "import keystore; keystore.write(\"password\", \"from-python ä\", \"ChemAssistent password\"); keystore.write(\"ai_token\", \"py-token\", \"ChemAssistent ai_token\")")
      "$kd" readall password ai_token
      "$kd" read password
      echo "== Go writes, Python reads"
      "$kd" write gemini_token "from-go ✓"
      "$kd" write password "go-replaced"
      (cd "$CHEM_REPO" && "$py" -c "import keystore; print(keystore.read_all([\"password\", \"ai_token\", \"gemini_token\"])); print(keystore.read(\"gemini_token\"))")
      echo "== Python deletes, Go sees it gone; Go deletes, Python sees it gone"
      (cd "$CHEM_REPO" && "$py" -c "import keystore; keystore.delete(\"ai_token\")")
      "$kd" readall password ai_token gemini_token
      "$kd" delete gemini_token
      (cd "$CHEM_REPO" && "$py" -c "import keystore; print(keystore.read_all([\"password\", \"gemini_token\"]))")
      "$kd" delete password
      ;;
  esac
'
