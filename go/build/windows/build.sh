#!/usr/bin/env bash
# Build the Windows bundle of the Go app. Run inside MSYS2 UCRT64 (setup in .github/workflows/go-release.yml):
#
#   go/build/windows/build.sh <out-dir>
#
# Needs: go 1.26 on the PATH (setup-go), the MSYS2 UCRT64 packages gcc pkgconf gtk3 gtksourceview4
# adwaita-icon-theme librsvg ntldd (binutils for windres comes with gcc).
#
# Result in <out-dir>:
#   ChemAssistentGo/        the bundle (flat: exes, DLLs, share/, lib/gdk-pixbuf-2.0/, etc/, skills/)
#   licenses-input/         what go/cmd/licenses reads (not shipped)
# License.md is written by licenses.sh, the zip by the workflow (pwsh Compress-Archive), both after the self-test.
#
# The DLLs are collected from the MSYS2 prefix only (Windows' own DLLs and the UCRT stay with Windows); GTK is
# linked dynamically (LGPL: the DLLs stay replaceable). Go never starts Python: nothing here does either.
set -euo pipefail

OUT="$(cygpath -u "${1:?usage: build.sh <out-dir>}")"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../../.." && pwd)"
P="${MINGW_PREFIX:?run this in an MSYS2 UCRT64 shell}"
B="$OUT/ChemAssistentGo"
LIC="$OUT/licenses-input"
# what `version` and the self-test report (VERSION from the workflow, like linux.sh --version)
VERSION="${VERSION:-$(git -C "$REPO" describe --tags --always 2>/dev/null || echo dev)}"
GUI_EXE="ChemAssistentGo.exe"
CONSOLE_EXE="chem-assistent-console.exe"
HEADLESS_EXE="chem-assistent-headless.exe"

export CGO_ENABLED=1
# gotk3 uses GTK APIs that GTK 3.24 has deprecated; keep the log readable.
export CGO_CFLAGS="${CGO_CFLAGS:--Wno-deprecated-declarations}"

rm -rf "$B" "$LIC"
mkdir -p "$B" "$LIC/texts"
: > "$LIC/owners.tsv"

# --- the app icon: .ico from the SVG (used by the exes and the shortcuts) ---------------------------------
ICONS="$OUT/icons"; rm -rf "$ICONS"; mkdir -p "$ICONS"
for s in 16 32 48 64 128 256; do
  rsvg-convert -w $s -h $s "$REPO/chem-assistent.svg" -o "$ICONS/$s.png"
done
( cd "$REPO/go" && go run ./cmd/mkico "$(cygpath -m "$ICONS/app.ico")" \
    "$(cygpath -m "$ICONS/16.png")" "$(cygpath -m "$ICONS/32.png")" "$(cygpath -m "$ICONS/48.png")" \
    "$(cygpath -m "$ICONS/64.png")" "$(cygpath -m "$ICONS/128.png")" "$(cygpath -m "$ICONS/256.png")" )
cp "$ICONS/app.ico" "$B/chem-assistent.ico"
# windres turns the .ico into a COFF object that go build links into the exe (the Go tool picks up *.syso).
SYSO="$REPO/go/cmd/chem-assistent/resource_windows_amd64.syso"
trap 'rm -f "$SYSO"' EXIT
echo "1 ICON \"$(cygpath -m "$ICONS/app.ico")\"" > "$ICONS/app.rc"
if windres -O coff -o "$SYSO" "$ICONS/app.rc"; then echo "icon resource: ok"; else echo "WARNING: windres failed, the exes get no icon" >&2; rm -f "$SYSO"; fi

# --- the two executables ------------------------------------------------------------------------------------
pkg-config --modversion gtk+-3.0 gtksourceview-4
( cd "$REPO/go"
  go version
  go build -trimpath -ldflags "-s -w -H=windowsgui -X main.Version=$VERSION" -o "$B/$GUI_EXE" ./cmd/chem-assistent
  go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o "$B/$CONSOLE_EXE" ./cmd/chem-assistent )

# The headless program (the Python package `chemassistent` starts it): a console program without cgo and
# without GTK, so no DLLs of the closure below belong to it. Its self-test: --version must say VERSION.
( cd "$REPO/go" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o "$B/$HEADLESS_EXE" ./cmd/chem-assistent-headless )
got="$("$B/$HEADLESS_EXE" --version | tr -d '\r')"
[ "$got" = "$VERSION" ] || { echo "$HEADLESS_EXE --version says '$got', expected '$VERSION'" >&2; exit 1; }

# own <bundle-relative path> <package owner of the source file>: one line of owners.tsv
own() { printf '%s\t%s\n' "$1" "$2" >> "$LIC/owners.tsv"; }
owner_of() { pacman -Qoq "$1" 2>/dev/null | head -1; }
# own_file <source file in the prefix> <bundle-relative path>
own_file() {
  local o; o="$(owner_of "$1")"
  [ -n "$o" ] || { echo "no package owns $1" >&2; exit 1; }
  own "$2" "$o"
}

# --- loadable modules and helpers first, so that their dependencies are collected too ---------------------
LOADERS="lib/gdk-pixbuf-2.0/2.10.0/loaders"
mkdir -p "$B/$LOADERS"
cp "$P/$LOADERS"/*.dll "$B/$LOADERS/"
for f in gspawn-win64-helper.exe gspawn-win64-helper-console.exe; do
  if [ -f "$P/bin/$f" ]; then cp "$P/bin/$f" "$B/"; own_file "$P/bin/$f" "$f"; fi
done
for f in "$B/$LOADERS"/*.dll; do own_file "$P/$LOADERS/$(basename "$f")" "$LOADERS/$(basename "$f")"; done

# --- recursive DLL closure from the mingw prefix only ---------------------------------------------------------
# ntldd -R prints "name => C:\path (0x...)"; anything not under $P/bin is Windows' own.
seen="$OUT/dlls.txt"; : > "$seen"
queue=("$B/$GUI_EXE" "$B/$CONSOLE_EXE" "$B"/gspawn-win64-helper*.exe "$B/$LOADERS"/*.dll)
while [ ${#queue[@]} -gt 0 ]; do
  cur="${queue[0]}"; queue=("${queue[@]:1}")
  while IFS= read -r line; do
    case "$line" in *"=>"*) ;; *) continue;; esac
    path="${line#*=> }"; path="${path%% (*}"
    if [ "$path" = "not found" ]; then echo "MISSING dependency of $cur: $line" >&2; MISSING=1; continue; fi
    u="$(cygpath -u "$path")"
    case "$u" in "$P"/bin/*.dll) ;; *) continue;; esac
    grep -qxF "$u" "$seen" && continue
    echo "$u" >> "$seen"
    cp "$u" "$B/"
    own_file "$u" "$(basename "$u")"
    queue+=("$u")
  done < <(ntldd -R "$cur" 2>/dev/null || true)
done
[ -z "${MISSING:-}" ] || { echo "unresolved DLL dependencies (listed above)" >&2; exit 1; }
echo "$(wc -l < "$seen") DLLs collected:"; sed 's|.*/||' "$seen" | sort | tr '\n' ' '; echo

# --- GTK data -----------------------------------------------------------------------------------------------------
mkdir -p "$B/share/glib-2.0/schemas" "$B/share/icons" "$B/etc"
for x in "$P"/share/glib-2.0/schemas/*.xml; do
  cp "$x" "$B/share/glib-2.0/schemas/"; own_file "$x" "share/glib-2.0/schemas/$(basename "$x")"
done
glib-compile-schemas "$B/share/glib-2.0/schemas"
cp -r "$P/share/icons/Adwaita" "$B/share/icons/"
# hicolor: only its index (GTK's fallback theme); the icons other packages put there are not needed.
mkdir -p "$B/share/icons/hicolor"
cp "$P/share/icons/hicolor/index.theme" "$B/share/icons/hicolor/"
own_file "$P/share/icons/hicolor/index.theme" "share/icons/hicolor"
cp -r "$P/share/gtksourceview-4" "$B/share/"
[ -d "$P/share/themes" ] && cp -r "$P/share/themes" "$B/share/"
# A data folder may hold files of several packages (Adwaita: adwaita-icon-theme and its legacy part):
# every owner of a file in it is listed.
own_dir() { # <source dir in the prefix> <bundle-relative path>
  local o
  o="$(find "$1" -type f -print0 | xargs -0 pacman -Qoq 2>/dev/null | sort -u)" || true
  [ -n "$o" ] || { echo "no package owns anything in $1" >&2; exit 1; }
  for p in $o; do own "$2" "$p"; done
}
own_dir "$P/share/icons/Adwaita" "share/icons/Adwaita"
own_dir "$P/share/gtksourceview-4" "share/gtksourceview-4"
[ -d "$P/share/themes" ] && own_dir "$P/share/themes" "share/themes"
if [ -d "$P/etc/gtk-3.0" ]; then
  cp -r "$P/etc/gtk-3.0" "$B/etc/"
  for f in "$P"/etc/gtk-3.0/*; do own_file "$f" "etc/gtk-3.0/$(basename "$f")"; done
fi
# The loader cache lists the loaders; the app rewrites its paths onto the bundle folder at start (bundle.go).
GDK_PIXBUF_MODULEDIR="$(cygpath -m "$B/$LOADERS")" gdk-pixbuf-query-loaders > "$B/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache"
echo "pixbuf loaders in the cache: $(grep -c '^"' "$B/lib/gdk-pixbuf-2.0/2.10.0/loaders.cache")"

# --- the app's own files ---------------------------------------------------------------------------------------------
cp -r "$REPO/skills" "$B/skills"
cp "$REPO/chem-assistent.svg" "$REPO/chem-assistent-panel.svg" "$B/"
cp "$REPO/LICENSE" "$B/LICENSE.txt"
cp "$REPO/uninstall-go.ps1" "$B/uninstall-go.ps1"
cat > "$B/build.json" <<JSON
{"app_commit": "$(git -C "$REPO" rev-parse --short HEAD 2>/dev/null || echo unknown)",
 "version": "$VERSION",
 "built": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
 "go": "$(go version | cut -d' ' -f3)",
 "gtk": "$(pkg-config --modversion gtk+-3.0)",
 "gtksourceview": "$(pkg-config --modversion gtksourceview-4)"}
JSON

# --- the license inputs: package metadata and license texts of every owner ---------------------------------------------
sort -u "$LIC/owners.tsv" -o "$LIC/owners.tsv"
: > "$LIC/packages.tsv"
for pkg in $(cut -f2 "$LIC/owners.tsv" | sort -u); do
  info="$(pacman -Qi "$pkg")"
  field() { printf '%s\n' "$info" | sed -n "s/^$1 *: //p" | head -1; }
  printf '%s\t%s\t%s\t%s\n' "$pkg" "$(field Version)" "$(field Licenses)" "$(field URL)" >> "$LIC/packages.tsv"
  mkdir -p "$LIC/texts/$pkg"
  # the package's files below share/licenses (flattened: "/" -> "__")
  # (a package without any is no error here: go/cmd/licenses reports it)
  { pacman -Ql "$pkg" | sed 's/^[^ ]* //' | grep '/share/licenses/' | grep -v '/$' || true; } | while IFS= read -r f; do
    [ -f "$f" ] || continue
    rel="${f#*/share/licenses/}"
    cp "$f" "$LIC/texts/$pkg/${rel//\//__}"
  done
  # a text the package does not ship, kept in the repo: go/build/windows/license-extra/<package without prefix>/*
  extra="$HERE/license-extra/${pkg#mingw-w64-ucrt-x86_64-}"
  if [ -d "$extra" ]; then cp "$extra"/* "$LIC/texts/$pkg/"; fi
done
tr '\t' '|' < "$LIC/packages.tsv"

du -sh "$B"
echo "bundle: $B"
echo "next: go/build/windows/licenses.sh <out-dir> writes License.md (fails when a license is missing)"
