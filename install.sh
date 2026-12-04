#!/usr/bin/env bash
# Install or update ChemAssistent for the current user. Safe to re-run.
#
# One file is enough:
#   curl -fsSL https://raw.githubusercontent.com/StarmanMartin/ChemAssistent/main/install.sh | bash
#
#   install.sh [--package TARBALL] [--no-apt] [--no-start] [--with-jupyter]
#
# CHEM_ASSISTENT_REF   release to install: the GitHub release "go-<ref>" (default main; in the install.sh
#                      of a release tag the branch it was built from; a "/" in a branch name becomes
#                      "-"). CHEM_ASSISTENT_REF=python-final installs the last
#                      Python version instead (fallback: it downloads that tag's install.sh and runs it).
#                      CHEM_ASSISTENT_REPO = the repository, as owner/name or as its GitHub URL
#                      (default StarmanMartin/ChemAssistent);
#                      CHEM_ASSISTENT_BASE_URL replaces
#                      https://github.com/<repo>/releases/download/go-<ref> (a mirror, or a test server)
# --package TARBALL    install this chem-assistent-go-linux-<arch>.tar.gz instead of downloading (its
#                      .sha256 next to it is checked when there is one)
# --no-apt             do not install system packages (containers, other distributions)
# --no-start           do not enable/start the systemd user service
# --with-jupyter       also set up a local JupyterLab in a Docker/Podman container (needs one of them;
#                      without it only says how to install one) and enter it in the settings
#
# The app lives in ~/.local/share/chem-assistent-go. An older Python version in
# ~/.local/share/chem-assistent is migrated: its service is stopped and disabled, and its folder (with
# the venv) is deleted after the new app passed `self-test`. The config, the keyring entries, the
# history, the lessons and all other state are never touched.
set -euo pipefail

APP_NAME="chem-assistent"
APP_DIR="${HOME}/.local/share/${APP_NAME}-go"
DATA_DIR="${XDG_DATA_HOME:-$HOME/.local/share}"
CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"
CONFIG_DIR="${CONFIG_HOME}/${APP_NAME}"
SERVICE_DIR="${CONFIG_HOME}/systemd/user"
SERVICE="${APP_NAME}.service"
DESKTOP_DIR="${DATA_DIR}/applications"
DESKTOP_FILES=("${APP_NAME}.desktop" "${APP_NAME}-settings.desktop")
ICON_DIR="${DATA_DIR}/icons/hicolor/scalable/apps"
REPO="${CHEM_ASSISTENT_REPO:-StarmanMartin/ChemAssistent}"
# install.sh and the .ps1 installers take the repository's URL: accept that form too.
REPO="${REPO%/}"; REPO="${REPO%.git}"; REPO="${REPO#https://github.com/}"; REPO="${REPO#http://github.com/}"
REF="${CHEM_ASSISTENT_REF:-main}"
# The Python version of before the move to Go (deleted by a migration).
PYTHON_APP_DIR="${HOME}/.local/share/${APP_NAME}"
PYTHON_FINAL_REF="python-final"

# Runs a command with the terminal as stdin: under "curl ... | bash" stdin is the script, and prompts
# must read from /dev/tty instead.
with_terminal() {
  if [[ -t 0 ]]; then
    "$@"
  elif (exec </dev/tty) 2>/dev/null; then
    "$@" </dev/tty
  else
    "$@" </dev/null
  fi
}

work=""

# CHEM_ASSISTENT_REF=python-final: fetch install.sh of that tag and run it as a file (it clones the
# tag itself); the old installer wants the repository as a git URL.
install_python_final() {
  local script="${CHEM_ASSISTENT_PYTHON_FINAL_SCRIPT:-}"
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  if [[ -z "$script" ]]; then
    script="$work/install-python.sh"
    local url="https://raw.githubusercontent.com/$REPO/$PYTHON_FINAL_REF/install.sh"
    echo "Downloading the Python version's installer from $url ..."
    curl -fsSL --retry 3 -o "$script" "$url" \
      || { echo "Error: could not download $url." >&2; return 1; }
  fi
  [[ -f "$script" ]] || { echo "Error: $script does not exist." >&2; return 1; }
  echo "Installing the last Python version (tag $PYTHON_FINAL_REF)."
  CHEM_ASSISTENT_REPO="https://github.com/$REPO.git" CHEM_ASSISTENT_REF="$PYTHON_FINAL_REF" bash "$script"
}

# Is there a Python version to migrate? (its folder has the app or the venv)
python_app_present() {
  [[ -f "$PYTHON_APP_DIR/app.py" || -d "$PYTHON_APP_DIR/.venv" ]]
}

# Everything runs inside main, called on the last line, so that bash has read the whole script before it
# starts (it may come through a pipe).
main() {
  local package="" use_apt=1 start=1 with_jupyter=0
  while (($#)); do
    case "$1" in
      --package) package="${2:?--package needs a file}"; shift 2 ;;
      --no-apt) use_apt=0; shift ;;
      --no-start) start=0; shift ;;
      --with-jupyter) with_jupyter=1; shift ;;
      -h|--help)
        # through a pipe (curl | bash) there is no file to print the header from
        if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
          sed -n '2,26p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
        else
          echo "install.sh [--package TARBALL] [--no-apt] [--no-start] [--with-jupyter]"
        fi
        return 0 ;;
      *) echo "unknown option: $1" >&2; return 2 ;;
    esac
  done

  if [[ "${EUID}" -eq 0 ]]; then
    echo "Run this script as your normal user, not with sudo." >&2
    echo "It asks for sudo itself when system packages are missing." >&2
    return 1
  fi

  # The fallback: the last Python version. Its installer is the install.sh of the tag python-final
  # (CHEM_ASSISTENT_PYTHON_FINAL_SCRIPT = a local copy, for the tests); it does not know the Go app's
  # options, and it replaces the Go app's service and menu entries (the Go folder stays).
  if [[ "$REF" == "$PYTHON_FINAL_REF" ]]; then
    install_python_final
    return $?
  fi

  local arch
  case "$(uname -m)" in
    x86_64) arch=amd64 ;;
    aarch64|arm64) arch=arm64 ;;
    *) echo "Error: unsupported architecture $(uname -m)." >&2; return 1 ;;
  esac

  # --- System packages ------------------------------------------------------------------------
  # GTK 3 and GtkSourceView 4 are linked dynamically; librsvg's pixbuf loader draws the SVG icons;
  # gnome-keyring is the Secret Service that keeps passwords and tokens (without one they stay in
  # config.json); xdg-utils and the Adwaita icons for links and symbolic icons.
  if ((use_apt)) && command -v apt-get >/dev/null 2>&1; then
    local packages=(libgtksourceview-4-0 librsvg2-common gnome-keyring xdg-utils adwaita-icon-theme curl ca-certificates)
    # the GTK package was renamed to libgtk-3-0t64 in Ubuntu 24.04
    if apt-cache show libgtk-3-0t64 >/dev/null 2>&1; then packages+=(libgtk-3-0t64); else packages+=(libgtk-3-0); fi
    local missing=() pkg
    for pkg in "${packages[@]}"; do
      if ! dpkg-query -W -f='${Status}' "$pkg" 2>/dev/null | grep -q "install ok installed"; then
        missing+=("$pkg")
      fi
    done
    if ((${#missing[@]})); then
      echo "Installing Ubuntu packages: ${missing[*]}"
      sudo apt-get update
      sudo apt-get install -y "${missing[@]}"
    else
      echo "Ubuntu packages already installed."
    fi
  fi

  # --- The release ----------------------------------------------------------------------------
  local tarball
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  if [[ -n "$package" ]]; then
    tarball="$package"
    [[ -f "$tarball" ]] || { echo "Error: $tarball does not exist." >&2; return 1; }
    if [[ -f "$tarball.sha256" ]]; then
      (cd "$(dirname "$tarball")" && sha256sum -c --status "$(basename "$tarball").sha256") \
        || { echo "Error: the checksum of $tarball does not match." >&2; return 1; }
    fi
  else
    local name="chem-assistent-go-linux-$arch.tar.gz"
    local base="${CHEM_ASSISTENT_BASE_URL:-https://github.com/$REPO/releases/download/go-${REF//\//-}}"
    echo "Downloading $base/$name ..."
    curl -fL --retry 3 --progress-bar -o "$work/$name" "$base/$name" \
      || { echo "Error: could not download $base/$name (is there a published build for linux-$arch? Only amd64 is built so far; otherwise build one with go/build/linux.sh and use --package)." >&2; return 1; }
    curl -fsSL --retry 3 -o "$work/$name.sha256" "$base/$name.sha256"
    (cd "$work" && sha256sum -c --status "$name.sha256") \
      || { echo "Error: the downloaded file does not match its checksum." >&2; return 1; }
    tarball="$work/$name"
  fi
  mkdir -p "$work/unpacked"
  tar -xzf "$tarball" -C "$work/unpacked"
  local src="$work/unpacked/chem-assistent"
  if [[ ! -x "$src/chem-assistent" ]]; then
    echo "Error: $tarball is not a ChemAssistent release (no chem-assistent program)." >&2
    return 1
  fi

  # --- Stop the running app -------------------------------------------------------------------
  # One app at a time (the Python version, if there is one, and the Go app share the unit name). A
  # Python version is migrated: its service is stopped and disabled now, its folder deleted at the end.
  local have_systemd=0 migrating=0 was_active=0
  python_app_present && migrating=1
  if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
    have_systemd=1
    if systemctl --user is-active --quiet "$SERVICE" 2>/dev/null; then
      was_active=1
      echo "Stopping the running $SERVICE."
      systemctl --user stop "$SERVICE" || true
    fi
    if ((migrating)); then
      systemctl --user disable "$SERVICE" >/dev/null 2>&1 || true
    fi
  fi
  if ((migrating)); then
    echo "Found the Python version in $PYTHON_APP_DIR: it is replaced by this one (config, keyring and history stay)."
  fi

  # --- Application ----------------------------------------------------------------------------
  # The whole folder is replaced, except workspace/ (what the app provisioned there).
  echo "Installing the application to $APP_DIR ..."
  mkdir -p "$(dirname "$APP_DIR")" "$CONFIG_DIR"
  rm -rf "$APP_DIR.new" "$APP_DIR.old"
  cp -r "$src" "$APP_DIR.new"
  if [[ -d "$APP_DIR/workspace" ]]; then
    rm -rf "$APP_DIR.new/workspace"
    mv "$APP_DIR/workspace" "$APP_DIR.new/workspace"
  fi
  [[ -d "$APP_DIR" ]] && mv "$APP_DIR" "$APP_DIR.old"
  mv "$APP_DIR.new" "$APP_DIR"
  chmod 0755 "$APP_DIR/chem-assistent"

  # --- Self-test (the gate for deleting the Python version) -----------------------------------
  # Against throwaway folders and an in-memory keyring: the user's own data is not touched. GTK is
  # checked only when there is a display. It runs before anything else starts the new program, so a
  # broken build (e.g. a missing library) ends here, where the previous state is put back.
  local selftest_args=()
  if [[ -z "${DISPLAY:-}" && -z "${WAYLAND_DISPLAY:-}" ]]; then selftest_args+=(--no-gtk); fi
  if ! "$APP_DIR/chem-assistent" self-test ${selftest_args[@]+"${selftest_args[@]}"}; then
    echo "Error: the self-test of the installed app failed." >&2
    # The previous Go version (if there was one) comes back, with its workspace/.
    if [[ -d "$APP_DIR.old" ]]; then
      if [[ -d "$APP_DIR/workspace" ]]; then
        rm -rf "$APP_DIR.old/workspace"
        mv "$APP_DIR/workspace" "$APP_DIR.old/workspace"
      fi
      rm -rf "$APP_DIR"
      mv "$APP_DIR.old" "$APP_DIR"
      echo "The previous version in $APP_DIR was put back." >&2
    fi
    if ((migrating)); then
      echo "The Python version in $PYTHON_APP_DIR was kept." >&2
      if ((have_systemd)); then systemctl --user enable "$SERVICE" >/dev/null 2>&1 || true; fi
    fi
    # The unit file was not replaced yet: this starts what ran before.
    if ((have_systemd && was_active)); then systemctl --user start "$SERVICE" || true; fi
    return 1
  fi
  rm -rf "$APP_DIR.old"
  echo "Installed ChemAssistent $(cat "$APP_DIR/VERSION" 2>/dev/null || echo '?')."

  # --- Configuration and the AI endpoint ------------------------------------------------------
  local created_config=0
  [[ -f "$CONFIG_DIR/config.json" ]] || created_config=1
  # An older install kept the KI-Toolbox key in environment.d; take it from there.
  local key_file="${CONFIG_HOME}/environment.d/50-ki-toolbox.conf"
  if [[ -z "${KI_TOOLBOX_API_KEY:-}" ]] && grep -qs '^KI_TOOLBOX_API_KEY=.' "$key_file"; then
    KI_TOOLBOX_API_KEY="$(sed -n 's/^KI_TOOLBOX_API_KEY=//p' "$key_file" | tail -n 1)"
    export KI_TOOLBOX_API_KEY
  fi
  # Not fatal (as in install.ps1): the settings can do it later, and an abort here would leave the
  # Python version's service stopped and disabled.
  with_terminal "$APP_DIR/chem-assistent" setup-ai \
    || echo "Warning: could not set up the AI endpoint in $CONFIG_DIR/config.json (do it in the settings)." >&2
  # The Python version's global hotkey (a GNOME shortcut that runs its hotkey.py): remove it while that
  # still exists; the Go app sets its own when it starts.
  if ((migrating)) && [[ -x "$PYTHON_APP_DIR/.venv/bin/python" && -f "$PYTHON_APP_DIR/hotkey.py" ]]; then
    "$PYTHON_APP_DIR/.venv/bin/python" "$PYTHON_APP_DIR/hotkey.py" --unregister 2>/dev/null || true
  fi

  # --- Optional local JupyterLab (T17) --------------------------------------------------------
  if ((with_jupyter)); then
    if command -v docker >/dev/null 2>&1 || command -v podman >/dev/null 2>&1; then
      echo "Setting up JupyterLab in a container (the first start downloads about 1 GB) ..."
      "$APP_DIR/chem-assistent" jupyter-container start \
        || echo "Warning: JupyterLab did not start; try later: $APP_DIR/chem-assistent jupyter-container start" >&2
    else
      echo "No Docker or Podman found, so no local JupyterLab was set up."
      echo "Install one (sudo apt install docker.io, or sudo apt install podman), then run:"
      echo "  $APP_DIR/chem-assistent jupyter-container start"
    fi
  fi

  # --- Menu entries and icons -----------------------------------------------------------------
  # .desktop files do not expand ~ or variables, so fill in the absolute path.
  mkdir -p "$DESKTOP_DIR" "$ICON_DIR"
  local desktop
  for desktop in "${DESKTOP_FILES[@]}"; do
    sed "s|@APP_DIR@|$APP_DIR|g" "$APP_DIR/share/$desktop.in" > "$DESKTOP_DIR/$desktop"
    chmod 0644 "$DESKTOP_DIR/$desktop"
  done
  install -m 0644 "$APP_DIR/share/chem-assistent.svg" "$ICON_DIR/chem-assistent.svg"
  # GTK trusts an existing icon cache over the directory, so refresh it.
  local icon_theme_dir
  icon_theme_dir="$(dirname "$(dirname "$ICON_DIR")")"
  if [[ -f "$icon_theme_dir/icon-theme.cache" ]] && command -v gtk-update-icon-cache >/dev/null 2>&1; then
    gtk-update-icon-cache --quiet --force --ignore-theme-index "$icon_theme_dir" || true
  fi
  if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$DESKTOP_DIR" 2>/dev/null || true
  fi

  # --- systemd user service (same unit name as the Python app: it is replaced) ----------------
  mkdir -p "$SERVICE_DIR"
  install -m 0644 "$APP_DIR/share/$SERVICE" "$SERVICE_DIR/$SERVICE"
  if ((have_systemd)); then
    systemctl --user daemon-reload
    if ((start)); then
      # reenable: link the unit to its current [Install] target
      systemctl --user reenable "$SERVICE" >/dev/null 2>&1 || systemctl --user enable "$SERVICE" >/dev/null 2>&1 || true
      if systemctl --user restart "$SERVICE"; then
        echo "Started $SERVICE."
      else
        echo "Warning: could not start $SERVICE (journalctl --user -u $SERVICE)." >&2
      fi
    fi
  else
    echo "No systemd user session here: wrote $SERVICE_DIR/$SERVICE but did not start anything."
    echo "Start the app with: $APP_DIR/chem-assistent --show"
  fi

  # --- The Python version is gone now ---------------------------------------------------------
  # Only its application folder (code and venv). Config, keyring entries, history, lessons and
  # everything else under ~/.config and ~/.local/state stay.
  if ((migrating)); then
    rm -rf "$PYTHON_APP_DIR"
    echo "Removed the Python version ($PYTHON_APP_DIR). Your config, keyring entries and history were kept."
  fi

  echo
  echo "Installed."
  if ((created_config)); then
    echo "Created $CONFIG_DIR/config.json (mode 0600): set URL, user and password in the settings."
  fi
  echo "Settings:  open \"ChemAssistent Settings\" from the application menu"
  echo "Use:       click the Chemotion icon in the top bar -> \"Ask Chemotion...\" (middle click opens it directly)"
  echo "Logs:      journalctl --user -u $SERVICE -f"
  echo "Remove:    uninstall.sh (config, history and the keyring entries are kept)"
  echo "The last Python version: CHEM_ASSISTENT_REF=python-final install.sh"
}

main "$@"
