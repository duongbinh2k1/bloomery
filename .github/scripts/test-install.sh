#!/bin/sh
# Checks install.sh against a release built from this checkout and served
# locally: a good archive installs and runs, a tampered one is refused.
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
srv=""
trap 'kill "$srv" 2>/dev/null || true; rm -rf "$tmp"' EXIT INT TERM
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$(uname -m)" in x86_64 | amd64) arch=amd64 ;; *) arch=arm64 ;; esac
v=v0.0.0-installtest

make -C "$root" release VERSION=$v RELEASE_PLATFORMS="$os/$arch" >/dev/null
mkdir -p "$tmp/rel/$v"
cp "$root"/dist/*.tar.gz "$root"/dist/SHA256SUMS "$tmp/rel/$v/"
rm -rf "$root/dist"
port=18765
(cd "$tmp/rel" && exec python3 -m http.server --bind 127.0.0.1 "$port" >/dev/null 2>&1) &
srv=$!
for _ in 1 2 3 4 5 6 7 8 9 10; do curl -fs "http://127.0.0.1:$port/" >/dev/null && break; sleep 0.5; done

run() { BLOOMERY_VERSION=$v BLOOMERY_DOWNLOAD_BASE="http://127.0.0.1:$port" BLOOMERY_INSTALL="$1" sh "$root/install.sh"; }
run "$tmp/ok"
"$tmp/ok/bloomery" version | grep -q "$v" || { echo "installed binary does not report $v"; exit 1; }

printf x >>"$tmp/rel/$v/bloomery_${v}_${os}_${arch}.tar.gz"
if run "$tmp/bad" 2>/dev/null; then echo "a tampered archive was installed"; exit 1; fi
[ ! -e "$tmp/bad/bloomery" ] || { echo "a tampered archive left a binary"; exit 1; }
echo "install.sh: ok"
