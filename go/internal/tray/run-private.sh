#!/bin/sh
# Runs the tray and notify tests inside a PRIVATE session bus, so nothing here
# can register an icon or show a notification on the user's real session bus.
# Adapted from internal/keystore/run-private.sh. No display is needed.
#   run-private.sh [packages...]   default: ./internal/tray/... ./internal/notify/...
set -eu
here=$(cd "$(dirname "$0")" && pwd)
gomod=$(cd "$here/../.." && pwd)   # .../go
[ "$#" -gt 0 ] || set -- ./internal/tray/... ./internal/notify/...
export CHEM_GOMOD="$gomod"
unset DISPLAY WAYLAND_DISPLAY
dbus-run-session -- sh -c '
  set -eu
  case "$DBUS_SESSION_BUS_ADDRESS" in
    *"/tmp/dbus-"*) ;;
    *) echo "not a private bus: $DBUS_SESSION_BUS_ADDRESS" >&2; exit 3 ;;
  esac
  export CHEMASSISTENT_PRIVATE_BUS=1
  export PATH="$PATH:/usr/local/go/bin"
  cd "$CHEM_GOMOD"
  go test -count=1 -race -v "$@"
' sh "$@"
