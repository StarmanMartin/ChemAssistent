#!/usr/bin/env bash
# Tests of install.sh / uninstall.sh (and their install-go.sh / uninstall-go.sh forwarders) in throwaway
# Docker containers. NOTHING runs on this machine: the scripts get their own HOME inside `docker run --rm`.
#
#   go/build/test-install.sh [--package TARBALL] [fresh|upgrade|all]
#
# fresh    ubuntu:24.04: install.sh from the tarball, files, idempotent re-run, `self-test` under Xvfb
#          (also with a private session bus and gnome-keyring: --real-keyring), uninstall.sh (also
#          removing a leftover Python app folder), the -go forwarders
# upgrade  ubuntu:26.04 (Python 3.14, which the old Python installer needs): the OLD installer (install.sh
#          of the last Python commit, from git: PYTHON_FINAL_COMMIT, default the tag python-final, else
#          1ea840c) installs the Python app, seed a conversation, a lesson and a secret (file mode);
#          install.sh --package with a failing self-test must keep the Python app and its service; the
#          real install.sh --package migrates (service stopped+disabled, unit -> Go, `self-test
#          --check-data` finds the data, ~/.local/share/chem-assistent gone, config/state kept); a second
#          run does not migrate again; CHEM_ASSISTENT_REF=python-final (the old installer taken from a
#          local file, CHEM_ASSISTENT_PYTHON_FINAL_SCRIPT) installs the Python app again; install.sh
#          migrates once more and the data is still there
# Without --package the tarball is built with linux.sh --docker (ubuntu:24.04 libraries).
# Needs network (apt, GitHub for the old installer's chemotionapi clone) and Docker.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
PACKAGE=""
WHAT=all
while (($#)); do
  case "$1" in
    --package) PACKAGE="$(cd "$(dirname "$2")" && pwd)/$(basename "$2")"; shift 2 ;;
    fresh|upgrade|all) WHAT="$1"; shift ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
command -v docker >/dev/null || { echo "docker is needed" >&2; exit 1; }

WORK="$(mktemp -d)"
chmod 755 "$WORK" # the container user must read it
trap 'rm -rf "$WORK"' EXIT
if [[ -z "$PACKAGE" ]]; then
  "$HERE/linux.sh" --docker --out "$WORK/dist" --version 0.0.0-test
  PACKAGE="$WORK/dist/chem-assistent-go-linux-amd64.tar.gz"
fi
cp "$PACKAGE" "$PACKAGE.sha256" "$WORK/" 2>/dev/null || cp "$PACKAGE" "$WORK/"
TARBALL="$(basename "$PACKAGE")"
# The last Python version's source tree (its install.sh finds app.py next to it and does not clone).
OLD_COMMIT="${PYTHON_FINAL_COMMIT:-$(git -C "$REPO" rev-parse --verify -q 'python-final^{commit}' || echo 1ea840c)}"
mkdir -p "$WORK/old"
git -C "$REPO" archive "$OLD_COMMIT" | tar -x -C "$WORK/old"
[[ -f "$WORK/old/install.sh" && -f "$WORK/old/app.py" ]] || { echo "$OLD_COMMIT is not the Python app's last commit" >&2; exit 1; }

# A stand-in for systemd's user manager (a container has none): records what the scripts do.
read -r -d '' SYSTEMCTL_STUB <<'STUB' || true
#!/bin/sh
echo "systemctl $*" >> /tmp/systemctl.log
[ "$1" = "--user" ] && shift
case "$1" in
  show-environment) exit 0 ;;
  is-active) [ -f /tmp/svc-active ] ;;
  is-enabled) [ -f /tmp/svc-enabled ] ;;
  start|restart) touch /tmp/svc-active ;;
  stop) rm -f /tmp/svc-active ;;
  enable|reenable) touch /tmp/svc-enabled ;;
  disable) rm -f /tmp/svc-enabled; case "$*" in *--now*) rm -f /tmp/svc-active ;; esac ;;
  *) exit 0 ;;
esac
STUB

# Common start of both containers: a normal user with sudo (the installers refuse root).
read -r -d '' PREPARE <<'PREP' || true
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq sudo ca-certificates curl xvfb xauth dbus dbus-x11 >/dev/null
useradd -m -s /bin/bash tester
echo 'tester ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/tester
printf '%s\n' "$SYSTEMCTL_STUB" > /usr/local/bin/systemctl
chmod 0755 /usr/local/bin/systemctl
PREP

fresh() {
  echo "=== fresh install in ubuntu:24.04 ==="
  docker run --rm -v "$REPO:/repo:ro" -v "$WORK:/pkg:ro" -e "SYSTEMCTL_STUB=$SYSTEMCTL_STUB" -e "TARBALL=$TARBALL" \
    ubuntu:24.04 bash -c "$PREPARE"'
cat > /home/tester/run.sh <<"RUN"
set -euo pipefail
cd "$HOME"
fail() { echo "FAIL: $*" >&2; exit 1; }
APP="$HOME/.local/share/chem-assistent-go"
echo "--- install.sh --package"
KI_TOOLBOX_API_KEY=ki-test-key /repo/install.sh --package "/pkg/$TARBALL"
for f in chem-assistent VERSION LICENSE share/chem-assistent.service skills/jupyter-calculations/SKILL.md; do [ -e "$APP/$f" ] || fail "missing $f"; done
[ "$("$APP/chem-assistent" version)" = "ChemAssistent 0.0.0-test" ] || fail "version: $("$APP/chem-assistent" version)"
D="$HOME/.local/share/applications"
grep -q "^Exec=$APP/chem-assistent --show$" "$D/chem-assistent.desktop" || fail "desktop Exec"
grep -q "^Exec=$APP/chem-assistent --settings$" "$D/chem-assistent-settings.desktop" || fail "settings desktop Exec"
! grep -q "@APP_DIR@" "$D"/*.desktop || fail "unexpanded @APP_DIR@"
[ -f "$HOME/.local/share/icons/hicolor/scalable/apps/chem-assistent.svg" ] || fail "icon"
grep -q "^ExecStart=%h/.local/share/chem-assistent-go/chem-assistent$" "$HOME/.config/systemd/user/chem-assistent.service" || fail "unit"
grep -q "systemctl --user restart chem-assistent.service" /tmp/systemctl.log || fail "service not started"
CFG="$HOME/.config/chem-assistent/config.json"
[ "$(stat -c %a "$CFG")" = 600 ] || fail "config mode $(stat -c %a "$CFG")"
grep -q "ki-test-key" "$CFG" || fail "token not in config.json (no keyring in the container)"
echo "--- second run keeps workspace/ and the config"
mkdir -p "$APP/workspace" && echo keep > "$APP/workspace/marker"
/repo/install.sh --package "/pkg/$TARBALL" >/dev/null
[ "$(cat "$APP/workspace/marker")" = keep ] || fail "workspace/ lost"
grep -q "ki-test-key" "$CFG" || fail "config lost"
echo "--- a broken update (every subcommand fails, e.g. a missing library) keeps the previous Go app running"
mkdir -p /tmp/broken && tar -xzf "/pkg/$TARBALL" -C /tmp/broken
printf "#!/bin/sh\necho broken >&2\nexit 1\n" > /tmp/broken/chem-assistent/chem-assistent
tar -czf /tmp/broken.tar.gz -C /tmp/broken chem-assistent
if /repo/install.sh --package /tmp/broken.tar.gz > /tmp/broken.log 2>&1; then fail "a broken update succeeded"; fi
[ "$("$APP/chem-assistent" version)" = "ChemAssistent 0.0.0-test" ] || fail "the previous Go app was not put back: $(tail -3 /tmp/broken.log)"
[ "$(cat "$APP/workspace/marker")" = keep ] || fail "workspace/ lost by the broken update"
[ -f /tmp/svc-active ] || fail "the service was not started again after the broken update"
[ ! -e "$APP.old" ] || fail "$APP.old left behind"
echo "--- --with-jupyter without Docker/Podman: a hint, the install goes on"
/repo/install.sh --package "/pkg/$TARBALL" --with-jupyter > /tmp/jup-none.log 2>&1 || fail "install failed without docker"
grep -q "No Docker or Podman found" /tmp/jup-none.log || fail "no hint without docker"
echo "--- --with-jupyter with a fake docker (records its arguments; no container is run)"
mkdir -p "$HOME/fakebin"
cat > "$HOME/fakebin/docker" <<"FAKE"
#!/bin/sh
echo "$*" >> /tmp/docker.log
if [ "$1 $2" = "container inspect" ]; then echo "Error: No such container: $3" >&2; exit 1; fi
exit 0
FAKE
chmod +x "$HOME/fakebin/docker"
PATH="$HOME/fakebin:$PATH" CHEMASSISTENT_JUPYTER_WAIT_S=3 /repo/install.sh --package "/pkg/$TARBALL" --with-jupyter > /tmp/jup.log 2>&1 || fail "install failed with fake docker"
grep -q "^run -d --name chem-assistent-jupyter --restart unless-stopped -v chem-assistent-jupyter:/home/jovyan/work -e JUPYTER_TOKEN --network host chem-assistent-jupyter:[0-9a-f]\{12\} start-notebook.py --ServerApp" /tmp/docker.log || fail "docker run argv: $(cat /tmp/docker.log)"
grep -q "JupyterLab did not start" /tmp/jup.log || fail "no warning although nothing answers"
grep -q "\"jupyter_url\": \"http://127.0.0.1:8899/\"" "$CFG" || fail "jupyter_url not saved"
grep -q "jupyter_token\": \"[0-9a-f]\{48\}\"" "$CFG" || fail "jupyter_token not saved (no keyring in the container: it stays in the file)"
tok=$(grep -o "jupyter_token\": \"[0-9a-f]*" "$CFG" | grep -o "[0-9a-f]*\$")
[ -n "$tok" ] && ! grep -q "$tok" /tmp/docker.log || fail "the Jupyter token is on the docker command line"
echo "--- self-test under Xvfb"
xvfb-run -a "$APP/chem-assistent" self-test
xvfb-run -a "$APP/chem-assistent" self-test --json > /tmp/self.json
grep -q "\"ok\": true" /tmp/self.json || fail "self-test --json not ok"
echo "--- self-test --real-keyring in a private session bus with gnome-keyring"
export XDG_DATA_HOME="$HOME/kr-data" XDG_RUNTIME_DIR=/tmp/kr-run
mkdir -p "$XDG_DATA_HOME" "$XDG_RUNTIME_DIR" && chmod 700 "$XDG_RUNTIME_DIR"
xvfb-run -a dbus-run-session -- sh -c "echo -n pw | gnome-keyring-daemon --unlock --components=secrets >/dev/null; exec \"$APP/chem-assistent\" self-test --real-keyring"
unset XDG_DATA_HOME XDG_RUNTIME_DIR
echo "--- uninstall.sh"
[ -x "$APP/uninstall.sh" ] || fail "uninstall.sh is not in the app folder"
"$APP/uninstall.sh"
[ ! -e "$APP" ] || fail "app dir still there"
[ ! -e "$D/chem-assistent.desktop" ] || fail "desktop file still there"
[ ! -e "$HOME/.config/systemd/user/chem-assistent.service" ] || fail "unit still there"
[ -f "$CFG" ] || fail "config removed"
echo "--- the install-go.sh / uninstall-go.sh forwarders"
/repo/install-go.sh --package "/pkg/$TARBALL" --no-start >/dev/null
[ -x "$APP/chem-assistent" ] || fail "install-go.sh installed nothing"
/repo/uninstall-go.sh >/dev/null
[ ! -e "$APP" ] || fail "uninstall-go.sh left the app dir"
echo "--- uninstall.sh also removes a leftover Python app folder, and keeps the config"
mkdir -p "$HOME/.local/share/chem-assistent/.venv" && touch "$HOME/.local/share/chem-assistent/app.py"
/repo/uninstall.sh >/dev/null
[ ! -e "$HOME/.local/share/chem-assistent" ] || fail "python app folder still there"
[ -f "$CFG" ] || fail "config removed"
echo "FRESH OK"
RUN
chown tester /home/tester/run.sh
su tester -c "bash /home/tester/run.sh" | tee /tmp/run.out
grep -qx "\(FRESH\|UPGRADE\) OK" /tmp/run.out || { echo "FAIL: the case did not reach its OK line"; exit 1; }
'
}

upgrade() {
  echo "=== upgrade from the Python app in ubuntu:26.04 (old installer from $OLD_COMMIT) ==="
  docker run --rm -v "$REPO:/repo:ro" -v "$WORK:/pkg:ro" -v "$WORK/old:/old:ro" -e "SYSTEMCTL_STUB=$SYSTEMCTL_STUB" -e "TARBALL=$TARBALL" \
    ubuntu:26.04 bash -c "$PREPARE"'
cat > /home/tester/seed.py <<"SEED"
import json, sys
import config, history, lessons
mode = sys.argv[1]
if mode == "seed":
    data = config.read_raw_config()
    data.update({"url": "https://eln.example.org", "ai_token": "py-secret-token", "use_keyring": False})
    config.save_raw_config(data)
    history.save("seed-conversation-1", "Seeded by the Python app", "alias.test",
                 [{"role": "user", "content": "hello"}, {"role": "assistant", "content": "hi"}], [])
    lessons.save_lesson("seeded-lesson", "other", "A lesson written by the Python app.")
else:  # "check": what the Python app finds
    data = config.read_raw_config()
    assert data["ai_token"] == "py-secret-token", data["ai_token"]
    assert data["url"] == "https://eln.example.org"
    assert [e.id for e in history.entries()] == ["seed-conversation-1"], history.entries()
    assert "seeded-lesson" in lessons.LESSONS_FILE.read_text()
    print("python check ok")
SEED
cat > /home/tester/run.sh <<"RUN"
set -euo pipefail
cd "$HOME"
fail() { echo "FAIL: $*" >&2; exit 1; }
PYAPP="$HOME/.local/share/chem-assistent"
GOAPP="$HOME/.local/share/chem-assistent-go"
UNIT="$HOME/.config/systemd/user/chem-assistent.service"
CFG="$HOME/.config/chem-assistent/config.json"
SEEDED_STATE="$HOME/.local/state/chem-assistent"
checkdata() {
  "$GOAPP/chem-assistent" self-test --check-data > /tmp/check.json
  want="$(printf %s py-secret-token | sha256sum | cut -d" " -f1)"
  grep -q "\"ai_token_sha256\": \"$want\"" /tmp/check.json || fail "token not read"
  grep -q "seed-conversation-1" /tmp/check.json || fail "conversation not found"
  grep -q "seeded-lesson" /tmp/check.json || fail "lesson not found"
  grep -q "https://eln.example.org" /tmp/check.json || fail "url not read"
}
echo "--- the old installer (the Python app)"
bash /old/install.sh
grep -q "share/chem-assistent/.venv/bin/python" "$UNIT" || fail "python unit"
echo "--- seed data with the Python modules"
(cd "$PYAPP" && PYTHONPATH="$PYAPP" .venv/bin/python /home/tester/seed.py seed)
grep -q py-secret-token "$CFG" || fail "secret not in the file"
touch /tmp/svc-active /tmp/svc-enabled  # the stub: the Python service is running and enabled
cp "$CFG" /tmp/config.before
find "$HOME/.local/state/chem-assistent" -type f | sort > /tmp/state.before

echo "--- install.sh with a failing self-test keeps the Python app"
mkdir -p /tmp/bad && tar -xzf "/pkg/$TARBALL" -C /tmp/bad
mv /tmp/bad/chem-assistent/chem-assistent /tmp/bad/chem-assistent/chem-assistent.real
printf "#!/bin/sh\ncase \"\$1\" in self-test) echo broken >&2; exit 1;; *) exit 0;; esac\n" > /tmp/bad/chem-assistent/chem-assistent
chmod +x /tmp/bad/chem-assistent/chem-assistent
tar -czf /tmp/bad.tar.gz -C /tmp/bad chem-assistent
if /repo/install.sh --package /tmp/bad.tar.gz > /tmp/bad.log 2>&1; then fail "install succeeded although the self-test failed"; fi
grep -q "self-test of the installed app failed" /tmp/bad.log || fail "no self-test message: $(tail -3 /tmp/bad.log)"
[ -d "$PYAPP/.venv" ] && [ -f "$PYAPP/app.py" ] || fail "python app dir was touched after a failed self-test"
grep -q "share/chem-assistent/.venv/bin/python" "$UNIT" || fail "unit changed after a failed self-test"
[ -f /tmp/svc-enabled ] && [ -f /tmp/svc-active ] || fail "python service not restored after a failed self-test"

echo "--- install.sh with a build where every subcommand fails (setup-ai too) keeps the Python app"
printf "#!/bin/sh\necho broken >&2\nexit 1\n" > /tmp/bad/chem-assistent/chem-assistent
tar -czf /tmp/bad2.tar.gz -C /tmp/bad chem-assistent
if /repo/install.sh --package /tmp/bad2.tar.gz > /tmp/bad2.log 2>&1; then fail "install succeeded with a broken build"; fi
[ -d "$PYAPP/.venv" ] && [ -f "$PYAPP/app.py" ] || fail "python app dir was touched (broken build)"
grep -q "share/chem-assistent/.venv/bin/python" "$UNIT" || fail "unit changed (broken build)"
[ -f /tmp/svc-enabled ] && [ -f /tmp/svc-active ] || fail "python service not restored (broken build): $(tail -3 /tmp/bad2.log)"

echo "--- install.sh --package (migration)"
: > /tmp/systemctl.log
/repo/install.sh --package "/pkg/$TARBALL" | tee /tmp/migrate.log
grep -q "Found the Python version" /tmp/migrate.log || fail "migration not announced"
grep -q "systemctl --user stop chem-assistent.service" /tmp/systemctl.log || fail "python service not stopped"
grep -q "systemctl --user disable chem-assistent.service" /tmp/systemctl.log || fail "python service not disabled"
grep -q "chem-assistent-go" "$UNIT" || fail "unit not taken over"
grep -q "systemctl --user restart chem-assistent.service" /tmp/systemctl.log || fail "go service not started"
[ ! -e "$PYAPP" ] || fail "the python app dir is still there"
[ -x "$GOAPP/chem-assistent" ] || fail "go app missing"
grep -q "^Exec=$GOAPP/chem-assistent --show$" "$HOME/.local/share/applications/chem-assistent.desktop" || fail "desktop file not from the Go app"
checkdata
cmp /tmp/config.before "$CFG" || echo "(config.json was rewritten by setup-ai: only the values count)"
grep -q py-secret-token "$CFG" || fail "secret lost from config.json"
find "$HOME/.local/state/chem-assistent" -type f | sort | diff - /tmp/state.before || fail "state files changed"

echo "--- a second install.sh does not migrate again"
/repo/install.sh --package "/pkg/$TARBALL" | tee /tmp/again.log >/dev/null
! grep -q "Found the Python version" /tmp/again.log || fail "migrated twice"

echo "--- CHEM_ASSISTENT_REF=python-final installs the Python app (old installer from a local file)"
CHEM_ASSISTENT_REF=python-final CHEM_ASSISTENT_PYTHON_FINAL_SCRIPT=/old/install.sh /repo/install.sh
grep -q "share/chem-assistent/.venv/bin/python" "$UNIT" || fail "python unit not installed by the python-final route"
[ -f "$PYAPP/app.py" ] && [ -d "$PYAPP/.venv" ] || fail "python app not installed by the python-final route"
(cd "$PYAPP" && PYTHONPATH="$PYAPP" .venv/bin/python /home/tester/seed.py check)

echo "--- install.sh migrates again; the data is still there"
/repo/install.sh --package "/pkg/$TARBALL" >/dev/null
[ ! -e "$PYAPP" ] || fail "the python app dir is still there (second migration)"
grep -q "chem-assistent-go" "$UNIT" || fail "unit not taken over (second migration)"
checkdata
echo "--- uninstall.sh"
/repo/uninstall.sh >/dev/null
[ ! -e "$GOAPP" ] && [ -f "$CFG" ] || fail "uninstall"
echo "UPGRADE OK"
RUN
chown tester /home/tester/run.sh /home/tester/seed.py
su tester -c "bash /home/tester/run.sh" | tee /tmp/run.out
grep -qx "\(FRESH\|UPGRADE\) OK" /tmp/run.out || { echo "FAIL: the case did not reach its OK line"; exit 1; }
'
}

case "$WHAT" in
  fresh) fresh ;;
  upgrade) upgrade ;;
  all) fresh; upgrade ;;
esac
