#!/bin/sh
# file-size: fail when a source file is longer than a limit (default 800
# lines), so no module grows into a place every story adds to. Vendored
# code and generated files (a "Code generated" or "@generated" marker in
# their first five lines) are skipped. Run it from the repository root:
#
#   sh "$BLOOMERY_CHECK_RULES/consistent-delivery/file-size.sh" [max-lines]
set -eu
max=${1:-800}
case $max in
'' | *[!0-9]*)
	echo "file-size: the limit must be a number of lines, not '$max'" >&2
	exit 2
	;;
esac
over=$(git ls-files -- '*.go' '*.py' '*.js' '*.jsx' '*.ts' '*.tsx' '*.java' '*.kt' \
	'*.rb' '*.rs' '*.cs' '*.php' '*.swift' '*.scala' '*.c' '*.cc' '*.cpp' '*.h' '*.hpp' |
	while IFS= read -r f; do
		case $f in
		(vendor/* | */vendor/* | node_modules/* | */node_modules/*) continue ;;
		esac
		[ -f "$f" ] || continue
		if head -n 5 "$f" | grep -q -e 'Code generated' -e '@generated'; then
			continue
		fi
		n=$(wc -l <"$f" | tr -d ' ')
		if [ "$n" -gt "$max" ]; then
			echo "$f: $n lines"
		fi
	done)
if [ -n "$over" ]; then
	printf '%s\n' "$over"
	echo "file-size: these files are longer than $max lines; split them by responsibility" >&2
	exit 1
fi
echo "file-size: every source file is within $max lines"
