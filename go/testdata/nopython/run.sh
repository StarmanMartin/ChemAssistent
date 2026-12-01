#!/usr/bin/env bash
# G3 acceptance: the Go side needs no local Python. Builds a live test as a static test binary
# (CGO_ENABLED=0) and runs it in a container that has no Python at all (busybox), against a
# Jupyter server and the ELN reachable over the host network. Docker is started here, never by Go.
#
#   run.sh [package [run-regex]]        default: ./internal/kernel  Live
#
# Environment:
#   CHEMASSISTENT_JUPYTER_URL         default http://localhost:8899
#   CHEMASSISTENT_JUPYTER_TOKEN_FILE  file with the Jupyter token (required; mounted read-only, never printed)
#   CHEMASSISTENT_ELN_CONFIG          JSON with ELN_URL, ELN_USER, ELN_PASS (default: the chemotionapi
#                                     test config; mounted read-only); "none" = no ELN tests
#   CHEMASSISTENT_ELN_URL             overrides ELN_URL of that file (e.g. http://localhost:3579)
#   NOPYTHON_IMAGE                    default busybox:stable (any image without python)
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
gomod="$(cd "$here/../.." && pwd)"
package="${1:-./internal/kernel}"
pattern="${2:-Live}"
image="${NOPYTHON_IMAGE:-busybox:stable}"
jupyter_url="${CHEMASSISTENT_JUPYTER_URL:-http://localhost:8899}"
token_file="${CHEMASSISTENT_JUPYTER_TOKEN_FILE:?set CHEMASSISTENT_JUPYTER_TOKEN_FILE to the file with the Jupyter token}"
eln_config="${CHEMASSISTENT_ELN_CONFIG-$HOME/Deveolop/KIT/chemotionapi/tests/config.json}"

[ -r "$token_file" ] || { echo "cannot read the token file" >&2; exit 2; }

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

echo "== building the static test binary of $package"
(cd "$gomod" && CGO_ENABLED=0 go test -c -o "$work/live.test" "$package")
if command -v file >/dev/null 2>&1; then file "$work/live.test" | sed 's/, BuildID.*//'; fi
if command -v ldd >/dev/null 2>&1 && ldd "$work/live.test" 2>&1 | grep -q 'not a dynamic'; then
	echo "statically linked: yes"
fi

echo "== proving that image $image has no python"
docker run --rm "$image" sh -c '
	found=""
	for name in python python3 python2 pypy pip pip3; do
		if command -v "$name" >/dev/null 2>&1; then found="$found $name"; fi
	done
	extra="$(find / -xdev \( -name "python*" -o -name "*.py" \) -not -path "/proc/*" 2>/dev/null | head -5)"
	if [ -n "$found$extra" ]; then echo "PYTHON FOUND:$found $extra"; exit 1; fi
	echo "no python, python3, pip or *.py file in the image"'

args=(--rm --network host
	-e HOME=/tmp -e CHEMASSISTENT_JUPYTER=1
	-e "CHEMASSISTENT_JUPYTER_URL=$jupyter_url"
	-e CHEMASSISTENT_JUPYTER_TOKEN_FILE=/run/secrets/jupyter-token
	-v "$work/live.test:/live.test:ro"
	-v "$token_file:/run/secrets/jupyter-token:ro")
if [ "$eln_config" != "none" ] && [ -r "$eln_config" ]; then
	args+=(-e CHEMASSISTENT_ELN=1 -e CHEMASSISTENT_ELN_CONFIG=/run/secrets/eln-config.json
		-v "$eln_config:/run/secrets/eln-config.json:ro")
	[ -z "${CHEMASSISTENT_ELN_URL:-}" ] || args+=(-e "CHEMASSISTENT_ELN_URL=$CHEMASSISTENT_ELN_URL")
fi

echo "== running it in $image (no python): -test.run $pattern"
docker run "${args[@]}" "$image" /live.test -test.v -test.count=1 -test.run "$pattern"
