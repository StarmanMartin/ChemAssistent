#!/usr/bin/env bash
# Build the Linux release tarball of the Go app: chem-assistent-go-linux-<amd64|arm64>.tar.gz (+ .sha256).
#
#   go/build/linux.sh [--out DIR] [--version V] [--licenses FILE] [--require-licenses] [--docker]
#
# --out DIR           where the tarball goes (default go/dist)
# --version V         what `chem-assistent version` says (default: git describe, else "dev")
# --licenses FILE     License.md to ship (go-release.yml makes it with go/cmd/licenses); without it the
#                     tarball has none, and with --require-licenses that is an error
# --docker            build inside ubuntu:24.04 (the glibc and GTK of the oldest supported system, so the
#                     binary runs on 24.04 and newer); without it the host's libraries are linked
# The tarball holds the dynamically linked binary (GTK 3, GtkSourceView 4 from apt on the user's system),
# skills/, the desktop-file and systemd templates, the icon, LICENSE and VERSION; install.sh unpacks it.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
OUT="$REPO/go/dist"
VERSION=""
LICENSES=""
REQUIRE_LICENSES=0
DOCKER=0
IMAGE="${CHEM_ASSISTENT_BUILD_IMAGE:-ubuntu:24.04}"

while (($#)); do
  case "$1" in
    --out) OUT="$2"; shift 2 ;;
    --version) VERSION="$2"; shift 2 ;;
    --licenses) LICENSES="$2"; shift 2 ;;
    --require-licenses) REQUIRE_LICENSES=1; shift ;;
    --docker) DOCKER=1; shift ;;
    -h|--help) sed -n '2,14p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd)"
if [[ -z "$VERSION" ]]; then
  VERSION="$(git -C "$REPO" describe --tags --always 2>/dev/null || echo dev)"
fi
if [[ -n "$LICENSES" ]]; then
  LICENSES="$(cd "$(dirname "$LICENSES")" && pwd)/$(basename "$LICENSES")"
fi
if ((REQUIRE_LICENSES)) && [[ ! -f "$LICENSES" ]]; then
  echo "error: --require-licenses needs --licenses FILE" >&2
  exit 1
fi

export VERSION REQUIRE_LICENSES
if ((DOCKER)); then
  # The same script inside the container: the source read-only, the output folder writable, the Go
  # toolchain and build caches in a named volume (the first run takes a few minutes).
  command -v docker >/dev/null || { echo "error: docker is needed for --docker" >&2; exit 1; }
  extra=()
  if [[ -n "$LICENSES" ]]; then extra+=(-v "$LICENSES:/license-file/License.md:ro"); fi
  docker run --rm -v "$REPO:/src:ro" -v "$OUT:/out" -v chem-assistent-go-build:/cache "${extra[@]}" \
    -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" -e VERSION -e REQUIRE_LICENSES "$IMAGE" bash -euo pipefail -c '
      export DEBIAN_FRONTEND=noninteractive
      apt-get update -qq
      apt-get install -y -qq --no-install-recommends ca-certificates curl git gcc libc6-dev pkg-config xz-utils \
        libgtk-3-dev libgtksourceview-4-dev >/dev/null
      want="$(sed -n "s/^toolchain go//p" /src/go/go.mod)"
      if [ ! -x "/cache/go-$want/go/bin/go" ]; then
        mkdir -p "/cache/go-$want"
        arch="$(dpkg --print-architecture)"
        curl -fsSL "https://go.dev/dl/go$want.linux-$arch.tar.gz" | tar -xz -C "/cache/go-$want"
      fi
      export PATH="/cache/go-$want/go/bin:$PATH" GOCACHE=/cache/gocache GOMODCACHE=/cache/gomod GOTOOLCHAIN=local GOFLAGS=-buildvcs=false
      args=(--out /out --version "$VERSION")
      if [ -f /license-file/License.md ]; then args+=(--licenses /license-file/License.md); fi
      if [ "$REQUIRE_LICENSES" = 1 ]; then args+=(--require-licenses); fi
      bash /src/go/build/linux.sh "${args[@]}"
      chown -R "$HOST_UID:$HOST_GID" /out'
  exit
fi

# --- native build -----------------------------------------------------------------------------
case "$(uname -m)" in
  x86_64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "error: unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac
NAME="chem-assistent-go-linux-$ARCH"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
PKG="$STAGE/chem-assistent"
mkdir -p "$PKG/share"

echo "Building chem-assistent $VERSION ($ARCH) ..."
(cd "$REPO/go" && CGO_ENABLED=1 CGO_CFLAGS="${CGO_CFLAGS:--Wno-deprecated-declarations}" \
  go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o "$PKG/chem-assistent" ./cmd/chem-assistent)
# The headless program (the Python package `chemassistent` starts it): no cgo, no GTK, a static binary.
(cd "$REPO/go" && CGO_ENABLED=0 \
  go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o "$PKG/chem-assistent-headless" ./cmd/chem-assistent-headless)
got="$("$PKG/chem-assistent-headless" --version)"
if [[ "$got" != "$VERSION" ]]; then
  echo "error: chem-assistent-headless --version says '$got', expected '$VERSION'" >&2; exit 1
fi

cp -r "$REPO/skills" "$PKG/skills"
# the uninstaller goes with the app (a curl|bash install has no checkout; Windows ships uninstall.ps1)
install -m 755 "$REPO/uninstall.sh" "$PKG/uninstall.sh"
find "$PKG/skills" -name '__pycache__' -prune -exec rm -rf {} +
install -m 0644 "$HERE/linux/chem-assistent.desktop.in" "$HERE/linux/chem-assistent-settings.desktop.in" "$PKG/share/"
install -m 0644 "$HERE/linux/chem-assistent.service" "$PKG/share/chem-assistent.service"
install -m 0644 "$REPO/chem-assistent.svg" "$PKG/share/chem-assistent.svg"
install -m 0644 "$REPO/LICENSE" "$PKG/LICENSE"
if [[ -n "$LICENSES" ]]; then
  install -m 0644 "$LICENSES" "$PKG/License.md"
else
  echo "warning: no --licenses file; the tarball has no License.md" >&2
fi
echo "$VERSION" > "$PKG/VERSION"

# The shared libraries the binary needs, for the record (install.sh installs their packages).
if command -v ldd >/dev/null; then
  ldd "$PKG/chem-assistent" | awk '$1 ~ /^lib/ {print $1}' | sort > "$PKG/share/needed-libraries.txt"
  if ldd "$PKG/chem-assistent" | grep -q 'not found'; then
    echo "error: the binary has unresolved libraries" >&2; ldd "$PKG/chem-assistent" | grep 'not found' >&2; exit 1
  fi
fi

chmod -R u+rwX,go+rX,go-w "$PKG"
tar --owner=0 --group=0 --numeric-owner --sort=name -C "$STAGE" -czf "$OUT/$NAME.tar.gz" chem-assistent
(cd "$OUT" && sha256sum "$NAME.tar.gz" > "$NAME.tar.gz.sha256")
echo "Wrote $OUT/$NAME.tar.gz ($(du -h "$OUT/$NAME.tar.gz" | cut -f1))"
