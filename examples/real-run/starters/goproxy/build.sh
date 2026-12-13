#!/bin/sh
# Builds an offline Go module proxy: the GOPROXY protocol as static files
# (<module>/@v/list, <version>.info, .mod, .zip), from the module sources
# in src/<module>@<version>/. Serve the output with any static file server
# (the README uses busybox httpd) or use it as GOPROXY=file://<out>.
#
#   examples/real-run/starters/goproxy/build.sh .bloomery/real-run/goproxy
set -eu
out=$1
src=$(cd "$(dirname "$0")/src" && pwd)
mkdir -p "$out"
out=$(cd "$out" && pwd)
rm -rf "${out:?}"/*
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$src"
for d in $(find . -type d -name '*@v*' | sed 's|^\./||' | sort); do
	mod=${d%@*}
	ver=${d##*@}
	dir="$out/$mod/@v"
	mkdir -p "$dir" "$tmp/$d"
	cp "$d/go.mod" "$dir/$ver.mod"
	printf '{"Version":"%s","Time":"2026-11-01T00:00:00Z"}\n' "$ver" >"$dir/$ver.info"
	echo "$ver" >>"$dir/list"
	cp -R "$d/." "$tmp/$d/"
	(cd "$tmp" && zip -qrXD "$dir/$ver.zip" "$d")
done
echo "module proxy in $out"
